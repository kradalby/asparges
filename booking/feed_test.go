package booking

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var weekend = feed("DTSTART:20270611T100000\nDTEND:20270613T170000")

// google serves *body, or fails with *status when it is set.
func google(t *testing.T, body *string, status *int) string {
	t.Helper()

	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		if *status != 0 {
			w.WriteHeader(*status)
			return
		}

		_, _ = w.Write([]byte(*body))
	}))
	t.Cleanup(srv.Close)

	return srv.URL
}

// clock is a time the test moves by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.t = c.t.Add(d)
}

// testFeed is a Feed on a fake clock against a fake Google, counting the
// times it tells the site to drop its pages.
type testFeed struct {
	*Feed

	clock   *clock
	body    string
	status  int
	path    string
	url     string
	changes int
}

func newTestFeed(t *testing.T) *testFeed {
	t.Helper()

	tf := &testFeed{
		clock: &clock{t: time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)},
		body:  weekend,
		path:  filepath.Join(t.TempDir(), FileName),
	}
	tf.url = google(t, &tf.body, &tf.status)
	tf.open()

	return tf
}

func (tf *testFeed) open() {
	tf.Feed = Open(Config{URL: tf.url, Path: tf.path, Now: tf.clock.now, Changed: func() { tf.changes++ }})
}

// read is one turn of Run: a read, then telling the site.
func (tf *testFeed) read() {
	tf.Refresh(context.Background())
	tf.Settle()
}

func (tf *testFeed) shown() bool {
	_, _, ok := tf.Shown()
	return ok
}

func TestFeedHidesAnOldCalendarAndShowsItAgain(t *testing.T) {
	tf := newTestFeed(t)

	// First start, nothing kept: no calendar until a read succeeds.
	require.False(t, tf.shown())
	tf.read()
	require.True(t, tf.shown())
	require.Equal(t, 1, tf.changes)
	require.InDelta(t, 1, testutil.ToFloat64(metricShown), 0)
	require.InDelta(t, 3, testutil.ToFloat64(metricTakenAhead), 0)

	// The same days again: the site told, for the later deadline its
	// pages carry.
	tf.clock.advance(Every)
	tf.read()
	require.Equal(t, 2, tf.changes)

	_, read, _ := tf.Shown()
	require.Equal(t, tf.clock.now(), read)

	// Google down: shown through five failed reads, the site told at each
	// (the pages' time left shrinks), hidden at the sixth, MaxAge after
	// the last good one.
	tf.status = http.StatusServiceUnavailable
	fetchFailed := testutil.ToFloat64(metricReads.WithLabelValues(resultFetch))

	for range 5 {
		tf.clock.advance(Every)
		tf.read()
		require.True(t, tf.shown())
	}

	require.Equal(t, 7, tf.changes)

	tf.clock.advance(Every)
	tf.read()
	require.False(t, tf.shown())
	require.Equal(t, 8, tf.changes)
	require.InDelta(t, 0, testutil.ToFloat64(metricShown), 0)
	require.InDelta(t, fetchFailed+6, testutil.ToFloat64(metricReads.WithLabelValues(resultFetch)), 0)

	tf.clock.advance(Every)
	tf.read()
	require.Equal(t, 8, tf.changes, "hidden stays hidden without telling the site again")

	// Back: shown at once.
	tf.status = 0
	tf.clock.advance(Every)
	tf.read()
	require.True(t, tf.shown())
	require.Equal(t, 9, tf.changes)
}

// The gauge counts taken days from today: every booking ahead gone must
// show however many the past holds, and a day passing leaves it.
func TestTakenAheadLeavesThePastOut(t *testing.T) {
	tf := newTestFeed(t)
	tf.body = feed("DTSTART;VALUE=DATE:20260105\nDTEND;VALUE=DATE:20260110", "DTSTART;VALUE=DATE:20261111\nDTEND;VALUE=DATE:20261113")
	tf.read()
	require.InDelta(t, 2, testutil.ToFloat64(metricTakenAhead), 0)

	tf.clock.advance(24 * time.Hour)
	tf.read()
	require.InDelta(t, 1, testutil.ToFloat64(metricTakenAhead), 0)
}

// A booking gone from the feed is a loss; one that passed, moved or was
// never read before is not.
func TestTakenLostCountsOnlyWhatAReadTookAway(t *testing.T) {
	const past = "DTSTART;VALUE=DATE:20260105\nDTEND;VALUE=DATE:20260110"

	tf := newTestFeed(t)
	start := testutil.ToFloat64(metricTakenLost)
	lost := func() float64 { return testutil.ToFloat64(metricTakenLost) - start }

	tf.body = feed(past, "DTSTART;VALUE=DATE:20261111\nDTEND;VALUE=DATE:20261114")
	tf.read()
	require.InDelta(t, 0, lost(), 0, "the first read has nothing to lose")

	tf.clock.advance(24 * time.Hour)
	tf.read()
	require.InDelta(t, 0, lost(), 0, "a day passed")

	tf.body = feed(past, "DTSTART;VALUE=DATE:20261211\nDTEND;VALUE=DATE:20261213")
	tf.read()
	require.InDelta(t, 0, lost(), 0, "the booking moved")

	// Across a restart too: the copy is what the site showed.
	tf.open()

	tf.body = feed(past)
	tf.read()
	require.InDelta(t, 2, lost(), 0, "every booking ahead gone")
	require.True(t, tf.shown())
}

// Run hides the calendar at the moment it turns MaxAge old, between reads.
func TestSettleBetweenReads(t *testing.T) {
	tf := newTestFeed(t)
	tf.read()

	tf.clock.advance(MaxAge - time.Second)
	tf.Settle()
	require.True(t, tf.shown())

	tf.clock.advance(time.Second)
	tf.Settle()
	require.False(t, tf.shown())
	require.Equal(t, 3, tf.changes)
}

// A read that hangs past the deadline does not hold the calendar shown.
func TestRunHidesWhileAReadHangs(t *testing.T) {
	var reading atomic.Bool

	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		reading.Store(true)
		<-block
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(block) })

	clk := &clock{t: time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)}
	path := filepath.Join(t.TempDir(), FileName)
	require.NoError(t, writeCopy(path, copyFile{Read: clk.now().Add(time.Second - MaxAge), Source: source(srv.URL), Feed: weekend}))

	var changes atomic.Int32

	f := Open(Config{URL: srv.URL, Path: path, Client: &http.Client{}, Now: clk.now, Changed: func() { changes.Add(1) }})
	_, _, ok := f.Shown()
	require.True(t, ok)

	// At the deadline before Run starts, on the test's clock, not a real one
	// a loaded runner overshoots: only Run's timer can tell the site, as the
	// read never ends.
	clk.advance(time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	go func() { _ = f.Run(ctx) }()

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		_, _, ok := f.Shown()
		assert.False(c, ok)
		assert.True(c, reading.Load())
		assert.Equal(c, int32(1), changes.Load(), "the site told while the read hangs")
	}, 5*time.Second, 20*time.Millisecond)
}

func TestRestartHonoursTheCopysAge(t *testing.T) {
	tf := newTestFeed(t)
	tf.read()

	tf.status = http.StatusInternalServerError

	// Ten minutes later, Google down: the copy is shown.
	tf.clock.advance(10 * time.Minute)
	tf.open()
	require.True(t, tf.shown())
	tf.read()
	require.True(t, tf.shown())

	// Two hours after the read: not shown, however new the process.
	tf.clock.advance(110 * time.Minute)
	tf.open()
	require.False(t, tf.shown())

	// A copy's file time does not count, only the read time in it.
	require.NoError(t, os.Chtimes(tf.path, tf.clock.now(), tf.clock.now()))
	tf.open()
	require.False(t, tf.shown())

	var c copyFile

	raw, err := os.ReadFile(tf.path)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &c))
	assert.Equal(t, time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC), c.Read.UTC())
}

// A copy is of one feed, read at a time that has passed: another feed's
// copy, or one a clock set back would make young for longer, is not shown.
func TestRestartTrustsOnlyItsOwnCopy(t *testing.T) {
	tf := newTestFeed(t)
	tf.read()

	tf.status = http.StatusInternalServerError

	tf.open()
	require.True(t, tf.shown())

	tf.url += "/another"
	tf.open()
	require.False(t, tf.shown(), "the configured feed changed")

	tf.url = strings.TrimSuffix(tf.url, "/another")
	tf.clock.advance(-time.Minute)
	tf.open()
	require.False(t, tf.shown(), "read in the future")

	// Too old at the start, it stays out when the clock is set back after.
	tf.clock.advance(time.Minute + MaxAge)
	tf.open()
	tf.clock.advance(-time.Minute)
	require.False(t, tf.shown(), "too old at the start")
}

func TestRefusedReadsKeepTheCopyAndCountAsRefused(t *testing.T) {
	tf := newTestFeed(t)
	tf.read()

	refused := testutil.ToFloat64(metricReads.WithLabelValues(resultRefused))

	for _, bad := range []string{
		"<html>Service unavailable</html>",
		"",
		strings.TrimSuffix(weekend, "END:VCALENDAR\r\n"),
		// One date nobody can read fails the whole read.
		feed("DTSTART:20270611T100000\nDTEND:20270613T170000", "DTSTART:not a date\nDTEND:20270614T200000"),
		// No bookings at all after a calendar full of them.
		feed(),
		feed("DTSTART:20270611T100000\nDTEND:20270613T170000\nSTATUS:CANCELLED"),
	} {
		tf.body = bad
		tf.clock.advance(Every)
		tf.read()
		require.Len(t, tf.days, 3)
	}

	assert.InDelta(t, refused+6, testutil.ToFloat64(metricReads.WithLabelValues(resultRefused)), 0)
	assert.False(t, tf.shown(), "six refused reads in a row hide it")
}

// Every result is exported from Open, before any read, so the first of
// one is an increase.
func TestEveryResultIsExported(t *testing.T) {
	newTestFeed(t)
	assert.Equal(t, 3, testutil.CollectAndCount(metricReads))
}

func TestFeedRefusesHugeBodies(t *testing.T) {
	tf := newTestFeed(t)
	tf.body = feed(strings.Repeat("X-PAD:"+strings.Repeat("x", 1000)+"\n", MaxBody/1000))
	tf.read()
	require.False(t, tf.shown())
}

func TestFeedIgnoresAnUnreadableCopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	require.NoError(t, os.WriteFile(path, []byte("garbage"), 0o600))

	_, _, ok := Open(Config{URL: "http://127.0.0.1:1/", Path: path}).Shown()
	assert.False(t, ok)
}

func TestFeedTimesOut(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-block }))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(block) })

	f := Open(Config{URL: srv.URL, Path: filepath.Join(t.TempDir(), FileName), Client: &http.Client{Timeout: 50 * time.Millisecond}})
	_, err := f.refresh(context.Background())
	require.Error(t, err)
}

// A fault in the reader is a refused read: the days kept stay, and the
// panic's words reach the log.
func TestReaderPanicIsARefusal(t *testing.T) {
	tf := newTestFeed(t)
	tf.read()

	// The reader asks the clock first: a clock that panics stands in for a
	// fault no known feed sets off.
	now := tf.cfg.Now
	tf.cfg.Now = func() time.Time { panic("boom") }
	result, err := tf.refresh(t.Context())
	tf.cfg.Now = now

	require.Equal(t, resultRefused, result)
	require.ErrorIs(t, err, errPanic)
	require.ErrorContains(t, err, "boom")
	require.Len(t, tf.days, 3)
}
