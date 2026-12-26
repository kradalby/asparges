package booking

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/kradalby/asparges/site"
)

// How often the feed is read, and how long after its last good read the
// calendar is still shown. The owner's rule: no calendar, and an alert, is
// better than a wrong one. A good read every Every keeps a new booking's
// lag short; MaxAge is six reads in a row failing, not one hiccup, and the
// longest the site will show bookings that may have changed since.
const (
	Every  = 5 * time.Minute
	MaxAge = 30 * time.Minute
)

const (
	// Timeout bounds one read.
	Timeout = 30 * time.Second
	// MaxBody is far over two years of bookings (Google's feed is about
	// 250 bytes an event) and well under what the server can hold.
	MaxBody = 4 << 20
)

// FileName is the last good copy of the feed and when it was read, in the
// data directory: not in tmp/, which the service empties at start.
const FileName = "calendar.json"

// copyFile is FileName's content. The read time is in it, not the file's
// mtime, which a copy or a restore changes. Source names the feed it is a
// copy of, so a calendar changed in the configuration is not the old one.
type copyFile struct {
	Read   time.Time `json:"read"`
	Source string    `json:"source"`
	Feed   string    `json:"feed"`
}

// source names the feed at url without keeping its address, which is a
// secret of sorts, on disk.
func source(url string) string {
	sum := sha256.Sum256([]byte(url))
	return hex.EncodeToString(sum[:])
}

// The read results: the feed could not be fetched, or its content was
// refused (no calendar, an event the reader cannot be sure of, no bookings).
const (
	resultOK      = "ok"
	resultFetch   = "fetch_failed"
	resultRefused = "refused"
)

var (
	metricReads = register(prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "asparges_calendar_reads_total",
		Help: "Reads of the booking calendar feed by result: ok, fetch_failed (network, timeout, HTTP status, size), refused (content the reader cannot be sure of).",
	}, []string{"result"}))
	metricLastRead = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "asparges_calendar_last_read_timestamp_seconds",
		Help: "When the booking calendar in use was last read whole from the feed; 0 is never.",
	})
	metricShown = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "asparges_calendar_shown",
		Help: "1 while the site shows the booking calendar, 0 while it is hidden for being older than its limit.",
	})
	metricEvents = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "asparges_calendar_events",
		Help: "Bookings (events not cancelled) in the booking calendar in use.",
	})
	// Only from today: the past days the feed also holds would hide every
	// future booking gone.
	metricTakenAhead = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "asparges_calendar_taken_dates_ahead",
		Help: "Taken days from today on in the booking calendar in use.",
	})
	// The gauge above falls as days pass too; this counts only what a read
	// took away, so an alert can tell the last booking gone from the last
	// booking over.
	metricTakenLost = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "asparges_calendar_taken_dates_lost_total",
		Help: "Fewer taken days from today on than in the read before, summed over reads.",
	})
	// The gauges exist only where a calendar is configured, so an alert on
	// them never fires for a site without one.
	registerGauges sync.Once
)

func register[C prometheus.Collector](c C) C {
	prometheus.MustRegister(c)
	return c
}

var (
	errStatus = errors.New("calendar feed answered")
	errEmpty  = errors.New("the calendar has no bookings at all: more likely a sharing change or a fault than every booking gone")
	errPanic  = errors.New("the calendar reader failed on this feed")
)

// Config configures a Feed.
type Config struct {
	// URL is the public iCal address. UseCalDAV selects a private collection instead.
	URL    string
	caldav *calDAVLogin
	// Path keeps the last good copy, so a restart while the feed is down
	// still has the bookings, within MaxAge of their read.
	Path string
	// Client reads the feed; one with Timeout when nil.
	Client *http.Client
	// Now is the clock that decides the days kept and their age; time.Now
	// when nil.
	Now func() time.Time
	// Changed is called when the pages that show the calendar must be made
	// again: on every read while it is shown, since they carry the time
	// left until its deadline, and when it is hidden.
	Changed func()
	Log     *slog.Logger
}

// Feed holds the taken days from the last good read of the calendar.
type Feed struct {
	cfg Config

	mu    sync.Mutex
	days  Days
	read  time.Time
	shown shownState

	// fails counts reads in a row that failed, for the journal.
	fails atomic.Int32
}

// shownState is what the site was last told to show.
type shownState struct {
	on   bool
	days Days
	read time.Time
}

// Open returns a Feed with the days of the last good copy, if there is one
// and it is younger than MaxAge. Run keeps them current.
func Open(cfg Config) *Feed {
	if cfg.caldav != nil {
		cfg.URL = cfg.caldav.URL
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: Timeout}
	}

	if cfg.Now == nil {
		cfg.Now = time.Now
	}

	if cfg.Changed == nil {
		cfg.Changed = func() {}
	}

	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}

	registerGauges.Do(func() {
		prometheus.MustRegister(metricLastRead, metricShown, metricEvents, metricTakenAhead, metricTakenLost)

		// At 0 from the start: a result first seen at 1 is no increase.
		for _, r := range []string{resultOK, resultFetch, resultRefused} {
			metricReads.WithLabelValues(r)
		}
	})

	f := &Feed{cfg: cfg}
	f.load()
	f.shown = f.current()
	f.publish()

	return f
}

// load reads the last good copy.
func (f *Feed) load() {
	raw, err := os.ReadFile(f.cfg.Path)

	switch {
	case errors.Is(err, os.ErrNotExist):
		return
	case err != nil:
		f.cfg.Log.Error("calendar: reading the last copy", "path", f.cfg.Path, "err", err)
		return
	}

	var c copyFile
	if err := json.Unmarshal(raw, &c); err != nil || c.Read.IsZero() {
		f.cfg.Log.Error("calendar: the last copy is unreadable", "path", f.cfg.Path, "err", err)
		return
	}

	now := f.cfg.Now()
	switch age := now.Sub(c.Read); {
	case c.Source != source(f.cfg.URL):
		f.cfg.Log.Error("calendar: the last copy is of another feed, or names none", "path", f.cfg.Path, "read", c.Read)
		return
	case age < 0:
		f.cfg.Log.Error("calendar: the last copy was read in the future", "path", f.cfg.Path, "read", c.Read)
		return
	case age >= MaxAge:
		// Left out, not kept hidden: a clock set back would show it again.
		f.cfg.Log.Info("calendar: the last copy is too old to show", "path", f.cfg.Path, "read", c.Read)
		return
	}

	days, bookings, err := f.parse([]byte(c.Feed))
	if err != nil {
		f.cfg.Log.Error("calendar: the last copy is unreadable", "path", f.cfg.Path, "err", err)
		return
	}

	// The same wall time, with now's monotonic reading: a decoded time has
	// none, so a clock set back would make the copy younger.
	f.days, f.read = days, now.Add(-now.Sub(c.Read))
	metricEvents.Set(float64(bookings))
}

// Shown are the taken days the site may show, when they were read, and
// whether it may: false when the calendar was never read whole or not for
// MaxAge. The map is never changed after it is returned.
func (f *Feed) Shown() (Days, time.Time, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.current()

	return s.days, s.read, s.on
}

// current is what the site should show now. Call with mu held.
func (f *Feed) current() shownState {
	// A read in the future is a clock set back: its age is unknown.
	if age := f.cfg.Now().Sub(f.read); f.days == nil || age < 0 || age >= MaxAge {
		return shownState{}
	}

	return shownState{on: true, days: f.days, read: f.read}
}

// Settle tells the site to make the calendar's pages again while it is
// shown, and once when it is hidden, and logs a change of what it shows.
// Run calls it after every read, failed or not, and at the moment the
// calendar would cross MaxAge.
func (f *Feed) Settle() {
	f.mu.Lock()
	cur := f.current()
	changed := cur.on != f.shown.on || cur.on && !maps.Equal(cur.days, f.shown.days)
	f.shown = cur
	f.mu.Unlock()

	f.publish()

	switch {
	case changed && cur.on:
		f.cfg.Log.Info("calendar: showing", "taken_days", len(cur.days))
	case changed:
		f.cfg.Log.Error("calendar: hidden, no good read for too long", "max_age", MaxAge)
	case !cur.on:
		return
	}

	f.cfg.Changed()
}

func (f *Feed) publish() {
	f.mu.Lock()
	defer f.mu.Unlock()

	metricLastRead.Set(0)
	if !f.read.IsZero() {
		metricLastRead.Set(float64(f.read.Unix()))
	}

	metricShown.Set(0)
	if f.shown.on {
		metricShown.Set(1)
	}

	metricTakenAhead.Set(float64(ahead(f.days, site.Today(f.cfg.Now()))))
}

// ahead counts the days from today on.
func ahead(days Days, today site.Date) int {
	n := 0

	for d := range days {
		if !d.Before(today) {
			n++
		}
	}

	return n
}

// Run reads the feed at start and every Every until ctx ends, and settles
// what the site shows after each read and when the last good read turns
// MaxAge old, on a timer of its own: a read that hangs must not keep the
// calendar shown past it. A failed read keeps what was there and waits
// for the next turn: never retried in a burst.
func (f *Feed) Run(ctx context.Context) error {
	expiry := time.AfterFunc(f.left(), f.Settle)
	defer expiry.Stop()

	t := time.NewTicker(Every)
	defer t.Stop()

	for {
		f.Refresh(ctx)

		if ctx.Err() != nil {
			return nil
		}

		f.Settle()
		expiry.Reset(f.left())

		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// left is how long until the last good read turns MaxAge old.
func (f *Feed) left() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.read.Add(MaxAge).Sub(f.cfg.Now())
}

// Refresh reads the feed once and keeps it if it is whole and certain.
// It counts and logs the result; Settle tells the site.
func (f *Feed) Refresh(ctx context.Context) {
	result, err := f.refresh(ctx)
	metricReads.WithLabelValues(result).Inc()

	if err == nil {
		f.fails.Store(0)
		return
	}

	if ctx.Err() != nil {
		return
	}

	f.cfg.Log.WarnContext(ctx, "calendar: read failed", "result", result, "in_a_row", f.fails.Add(1), "err", err)
}

func (f *Feed) refresh(ctx context.Context) (string, error) {
	body, err := f.fetch(ctx)
	if err != nil {
		return resultFetch, err
	}

	days, bookings, err := f.parse(body)
	if err != nil {
		return resultRefused, err
	}

	now := f.cfg.Now()

	if err := writeCopy(f.cfg.Path, copyFile{Read: now, Source: source(f.cfg.URL), Feed: string(body)}); err != nil {
		// The days are good; a restart before the next read loses them.
		f.cfg.Log.ErrorContext(ctx, "calendar: keeping a copy", "err", err)
	}

	// Both on this read's day, so a day passing between reads is no loss.
	today := site.Today(now)

	f.mu.Lock()
	metricTakenLost.Add(float64(max(0, ahead(f.days, today)-ahead(days, today))))
	f.days, f.read = days, now
	f.mu.Unlock()

	metricEvents.Set(float64(bookings))
	f.publish()

	return resultOK, nil
}

func (f *Feed) fetch(ctx context.Context) ([]byte, error) {
	method, status := http.MethodGet, http.StatusOK
	var payload io.Reader
	client := *f.cfg.Client
	if f.cfg.caldav != nil {
		method, status, payload = "REPORT", http.StatusMultiStatus, strings.NewReader(calendarQuery)
		// Credentials belong only to the configured collection.
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	req, err := http.NewRequestWithContext(ctx, method, f.cfg.URL, payload)
	if err != nil {
		return nil, err
	}
	if login := f.cfg.caldav; login != nil {
		req.SetBasicAuth(login.Username, login.Password)
		req.Header.Set("Depth", "1")
		req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	}

	req.Header.Set("User-Agent", "asparges (+https://aspargesgaarden.no)")

	resp, err := client.Do(req)
	if err != nil {
		// The collection path can identify the calendar owner.
		if e, ok := errors.AsType[*url.Error](err); ok && f.cfg.caldav != nil {
			return nil, fmt.Errorf("CalDAV request: %w", e.Err)
		}
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != status {
		return nil, fmt.Errorf("%w %d", errStatus, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return nil, err
	}

	if len(body) > MaxBody {
		return nil, fmt.Errorf("%w: over %d bytes", errStatus, MaxBody)
	}

	return body, nil
}

// parse reads body into the taken days from the start of last year to the
// end of four years ahead (the feed holds the past too, and nothing is
// booked further out), and counts its bookings. A calendar without any is
// refused.
func (f *Feed) parse(body []byte) (days Days, bookings int, err error) {
	// A fault in the reader refuses the feed like any doubt: a panic would
	// stop the site, and its restart would read the same feed again.
	defer func() {
		if p := recover(); p != nil {
			days, bookings, err = nil, 0, fmt.Errorf("%w: %v\n%s", errPanic, p, debug.Stack())
		}
	}()

	y := site.Today(f.cfg.Now()).Year
	first, last := site.Date{Year: y - 1, Month: time.January, Day: 1}, site.Date{Year: y + 4, Month: time.December, Day: 31}

	calendars := []io.Reader{bytes.NewReader(body)}
	if f.cfg.caldav != nil {
		calendars, err = calDAVCalendars(body)
		if err != nil {
			return nil, 0, err
		}
	}
	spans, bookings, err := parse(midnight(first, 0), midnight(last, 1), calendars...)
	if err != nil {
		return nil, 0, err
	}

	if bookings == 0 {
		return nil, 0, errEmpty
	}

	return taken(spans, first, last), bookings, nil
}

// writeCopy replaces path with c whole or not at all.
func writeCopy(path string, c copyFile) error {
	body, err := json.Marshal(c)
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // gone after the rename

	_, err = tmp.Write(body)
	if err == nil {
		err = tmp.Sync()
	}

	if cerr := tmp.Close(); err == nil {
		err = cerr
	}

	if err != nil {
		return err
	}

	return os.Rename(tmp.Name(), path)
}
