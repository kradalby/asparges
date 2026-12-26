// Package booking reads the farm's public booking calendar (Google's iCal
// feed) and tells which days in Oslo are taken. The server reads the feed on
// a timer and keeps the last good copy on disk, so the site never waits for
// Google and survives it being down.
package booking

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/kradalby/asparges/site"
)

// span is one booking, [start, end).
type span struct{ start, end time.Time }

// maxLine bounds one unfolded content line: Google's are under a hundred
// bytes, and a feed must not make the reader grow a line without end.
const maxLine = 64 << 10

var (
	errNotCalendar = errors.New("not an iCalendar feed")
	// errUnreadable is an event the reader cannot be sure of. It fails the
	// whole read: leaving the event out could show a booked day free.
	errUnreadable = errors.New("an event the calendar cannot read")
)

// event is a VEVENT's properties the reader uses.
type event struct {
	// n is its place in the feed, to name it when it has no UID.
	n                    int
	uid                  string
	start, end, duration prop
	// recurrenceID marks one time of a repeating event, moved, changed or
	// cancelled: it stands in for the time the rule makes.
	recurrenceID            prop
	rrules, rdates, exdates []prop
	// unsupported names a property the reader cannot follow.
	unsupported string
	cancelled   bool
	// seen are the properties of once it has.
	seen map[string]bool
}

type prop struct {
	params map[string]string
	value  string
	set    bool
	// floating is the calendar's zone, once its header has been read.
	floating **time.Location
}

// Expand all calendars in one pass so a CalDAV response shares the same
// work limit as a single iCal feed.
func parse(lo, hi time.Time, calendars ...io.Reader) (spans []span, bookings int, err error) {
	var events []*event
	for _, r := range calendars {
		items, err := readCalendar(r)
		if err != nil {
			return nil, 0, err
		}
		events = append(events, items...)
	}

	for _, e := range events {
		if !e.cancelled {
			bookings++
		}
	}

	spans, err = expand(events, lo, hi)

	return spans, bookings, err
}

// readCalendar accepts one whole VCALENDAR. A cut-off body or a single
// unreadable event must fail the read or a booked day could appear free.
func readCalendar(r io.Reader) ([]*event, error) {
	var (
		stack   []string
		ev      *event
		events  []*event
		ended   bool
		started bool
		// floating is the calendar's own zone (X-WR-TIMEZONE), for times
		// written without one.
		floating *time.Location
	)

	handle := func(l string) error {
		name, params, value, ok := contentLine(l)

		// Before any line is skipped: nothing outside the calendar is let by.
		switch {
		case ended:
			// A second calendar, whole or cut off, is not the one read.
			return fmt.Errorf("%w: %.40q after END:VCALENDAR", errNotCalendar, l)
		case !started && (name != "BEGIN" || !strings.EqualFold(value, "VCALENDAR")):
			return errNotCalendar
		}

		started = true

		if skip, err := ev.check(l, name, params, ok); skip || err != nil {
			return err
		}

		switch name {
		case "BEGIN":
			c := strings.ToUpper(value)
			// A calendar or an event anywhere else would be left out unread.
			if (c == "VCALENDAR") != (len(stack) == 0) || c == "VEVENT" && len(stack) != 1 {
				return fmt.Errorf("%w: BEGIN:%s out of place", errNotCalendar, value)
			}

			// Google writes only these (a busy-only calendar too: its busy
			// times are events); another, a VFREEBUSY say, could hold busy
			// time the reader would leave out.
			if len(stack) == 1 && c != "VEVENT" && c != "VTIMEZONE" {
				return fmt.Errorf("%w: a %s, which the reader does not read", errNotCalendar, value)
			}

			stack = append(stack, c)
			if c == "VEVENT" {
				ev = &event{n: len(events) + 1, seen: map[string]bool{}}
			}

			return nil
		case "END":
			if len(stack) == 0 || stack[len(stack)-1] != strings.ToUpper(value) {
				return fmt.Errorf("%w: END:%s out of place", errNotCalendar, value)
			}

			if len(stack) == 2 && ev != nil {
				events = append(events, ev)
				ev = nil
			}

			stack = stack[:len(stack)-1]
			ended = len(stack) == 0

			return nil
		}

		if name == "X-WR-TIMEZONE" && len(stack) == 1 {
			loc, err := zone(value)
			if err != nil || floating != nil {
				return fmt.Errorf("%w: X-WR-TIMEZONE %q unknown or twice", errNotCalendar, value)
			}

			floating = loc
		}

		// Only the event's own properties: an alarm inside it has others.
		if ev != nil && len(stack) == 2 {
			return ev.set(name, prop{params: params, value: value, set: true, floating: &floating})
		}

		return nil
	}

	if err := unfold(r, handle); err != nil {
		return nil, err
	}

	if !ended {
		return nil, fmt.Errorf("%w: no END:VCALENDAR", errNotCalendar)
	}

	// A CalDAV event query must return an event in each calendar object.
	if len(events) == 0 {
		return nil, errEmpty
	}

	return events, nil
}

// once are the properties an event has at most one of (RFC 5545): with
// two, the reader would have to pick.
var once = map[string]bool{"UID": true, "DTSTART": true, "DTEND": true, "DURATION": true, "RECURRENCE-ID": true, "STATUS": true}

// set keeps the property name of e that the reader uses.
func (e *event) set(name string, p prop) error {
	if once[name] {
		if e.seen[name] {
			return e.fail("%s twice", name)
		}

		e.seen[name] = true
	}

	params, value := p.params, p.value

	switch name {
	case "UID":
		e.uid = value
	case "DTSTART":
		e.start = p
	case "DTEND":
		e.end = p
	case "DURATION":
		e.duration = p
	case "RECURRENCE-ID":
		e.recurrenceID = p
		// One time (RFC 5545 ridval), unlike EXDATE: a list would cancel
		// or move several bookings with one stand-in.
		if strings.Contains(value, ",") {
			return e.fail("RECURRENCE-ID:%s is more than one time", value)
		}

		if params["RANGE"] != "" {
			e.unsupported = "RECURRENCE-ID;RANGE=" + params["RANGE"]
		}
	case "RRULE":
		e.rrules = append(e.rrules, p)
	case "RDATE":
		e.rdates = append(e.rdates, p)
	case "EXDATE":
		e.exdates = append(e.exdates, p)
	case "EXRULE":
		e.unsupported = "EXRULE"
	case "STATUS":
		e.cancelled = strings.EqualFold(value, "CANCELLED")
	}

	return nil
}

// name says which event it is, for the journal.
func (e *event) name() string {
	if e.uid != "" {
		return "event UID " + e.uid
	}

	return fmt.Sprintf("event %d", e.n)
}

// fail is an error about e that fails the read.
func (e *event) fail(format string, args ...any) error {
	return fmt.Errorf("%w: %s: %s", errUnreadable, e.name(), fmt.Sprintf(format, args...))
}

// unfold calls handle with each content line of r, its folds joined: a
// line that starts with a space or tab continues the one before.
func unfold(r io.Reader, handle func(string) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), maxLine)

	var line strings.Builder

	first := true

	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), "\r")
		if first {
			l, first = strings.TrimPrefix(l, "\xef\xbb\xbf"), false
		}

		if l != "" && (l[0] == ' ' || l[0] == '\t') {
			if line.Len()+len(l)-1 > maxLine {
				return fmt.Errorf("%w: a line longer than %d bytes", errNotCalendar, maxLine)
			}

			line.WriteString(l[1:])

			continue
		}

		if line.Len() > 0 {
			if err := handle(line.String()); err != nil {
				return err
			}
		}

		line.Reset()
		line.WriteString(l)
	}

	if err := sc.Err(); err != nil {
		return fmt.Errorf("%w: %w", errNotCalendar, err)
	}

	if line.Len() > 0 {
		return handle(line.String())
	}

	return nil
}

// contentLine splits NAME;PARAM=V;…:VALUE. A colon or semicolon inside a
// quoted parameter value is not a separator. A name that is not one is no
// content line; a parameter that is not one, or one given twice, leaves
// params nil, which matters only for a property the reader uses.
func contentLine(l string) (name string, params map[string]string, value string, ok bool) {
	var head []string

	quoted, from := false, 0

	for i := range len(l) {
		c := l[i]
		if c == '"' {
			quoted = !quoted
		}

		if quoted || c != ';' && c != ':' {
			continue
		}

		head = append(head, l[from:i])
		from = i + 1

		if c == ':' {
			value, ok = l[i+1:], true
			break
		}
	}

	if !ok || !isName(head[0]) {
		return "", nil, "", false
	}

	name, params = strings.ToUpper(head[0]), map[string]string{}

	for _, p := range head[1:] {
		k, v, found := strings.Cut(p, "=")
		k = strings.ToUpper(k)

		if _, twice := params[k]; !found || twice || !isName(k) {
			return name, nil, value, true
		}

		params[k] = strings.Trim(v, `"`)
	}

	return name, params, value, true
}

// check judges a content line split by contentLine, in event e or none:
// an error for one that is no line, or has broken parameters on a property
// the reader uses; skip for broken parameters elsewhere, which iCloud
// writes on its own X- lines.
func (e *event) check(l, name string, params map[string]string, ok bool) (skip bool, err error) {
	var why string

	switch {
	case !ok:
		why = fmt.Sprintf("a line that is not NAME:VALUE: %.40q", l)
	case params == nil && used[name]:
		why = name + " with a parameter that is not one, or one twice"
	default:
		return params == nil, nil
	}

	if e != nil {
		return false, e.fail("%s", why)
	}

	return false, fmt.Errorf("%w: %s", errNotCalendar, why)
}

// used are the properties the reader reads, in the calendar or an event.
var used = map[string]bool{
	"BEGIN": true, "END": true, "X-WR-TIMEZONE": true, "UID": true, "DTSTART": true, "DTEND": true, "DURATION": true,
	"RECURRENCE-ID": true, "RRULE": true, "RDATE": true, "EXDATE": true, "EXRULE": true, "STATUS": true,
}

// isName reports whether s is an iCalendar name: letters, digits, dashes.
func isName(s string) bool {
	return s != "" && strings.TrimLeft(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-") == ""
}

// times is the event's first time, and end, the end of a time of it that
// starts at t. One with a start and no end or length is an instant (RFC
// 5545): it takes no time.
func (e *event) times() (first span, allDay bool, end func(t time.Time) time.Time, err error) {
	if !e.start.set {
		return span{}, false, nil, e.fail("no DTSTART")
	}

	start, allDay, err := e.start.time()
	if err != nil {
		return span{}, false, nil, e.fail("DTSTART:%s: %v", e.start.value, err)
	}

	switch {
	case e.end.set && e.duration.set:
		return span{}, false, nil, e.fail("both DTEND and DURATION")
	case e.end.set:
		stop, endAllDay, err := e.end.time()
		if err != nil {
			return span{}, false, nil, e.fail("DTEND:%s: %v", e.end.value, err)
		}

		if endAllDay != allDay {
			return span{}, false, nil, e.fail("DTSTART and DTEND are not both days or both times")
		}

		// RFC 5545: every time of a repeat lasts as long as the first, in
		// days for days (a DST day is 23 or 25 hours), exactly for times;
		// in seconds, as a time.Duration ends at 292 years.
		secs := stop.Unix() - start.Unix()
		end = func(t time.Time) time.Time { return time.Unix(t.Unix()+secs, 0).In(t.Location()) }
		if allDay && !stop.Before(start) {
			end = dayLong(daysBetween(site.DateOf(start), site.DateOf(stop)))
		}
	case e.duration.set:
		d, err := duration(e.duration.value)
		if err != nil {
			return span{}, false, nil, e.fail("DURATION:%s: %v", e.duration.value, err)
		}

		end = d.after
		if allDay {
			// To the midnight after its real end: 24 hours from the 23-hour
			// spring day reach into the next.
			end = func(t time.Time) time.Time {
				done := d.after(t)

				m := midnight(site.DateOf(done), 0)
				if m.Before(done) {
					m = midnight(site.DateOf(done), 1)
				}

				return later(m, dayLong(1)(t))
			}
		}
	case allDay:
		end = dayLong(1)
	default:
		end = func(t time.Time) time.Time { return t }
	}

	first = span{start, end(start)}
	if first.end.Before(start) {
		return span{}, false, nil, e.fail("ends before it starts")
	}

	return first, allDay, end, nil
}

// dayLong is the end of an all-day event of n days that starts at t. Under
// a day (Yahoo's DTEND on its DTSTART, Apple's PT0S) is read as one, and
// hours as the days they reach into (times): the only readings that never
// free a day the event was meant to take.
func dayLong(n int) func(t time.Time) time.Time {
	n = max(1, n)
	return func(t time.Time) time.Time { return t.AddDate(0, 0, n) }
}

// time reads a DATE or DATE-TIME value: a day is Oslo's, a time is in its
// TZID, in UTC, or without either in the calendar's own zone. A zone the
// binary does not know (Outlook's Windows names) is an error, not a guess.
func (p prop) time() (t time.Time, allDay bool, err error) {
	clock, allDay, err := p.clock()
	if err != nil || allDay {
		return clock, allDay, err
	}

	switch {
	case strings.HasSuffix(p.value, "Z") && p.params["TZID"] != "":
		return time.Time{}, false, errors.New("a UTC time with a TZID")
	case strings.HasSuffix(p.value, "Z"):
		return clock, false, nil
	}

	loc, err := p.zone()
	if err != nil {
		return time.Time{}, false, err
	}

	t, _ = wall(clock, loc)

	return t, false, nil
}

// clock is p's day (in Oslo) or its date and time as written, in UTC
// whatever its zone.
func (p prop) clock() (t time.Time, allDay bool, err error) {
	v := p.value

	switch kind := strings.ToUpper(p.params["VALUE"]); {
	case kind == "DATE" || kind == "" && len(v) == 8:
		t, err = time.ParseInLocation("20060102", v, site.Oslo)
		return t, true, err
	case kind != "" && kind != "DATE-TIME":
		return time.Time{}, false, fmt.Errorf("VALUE=%s", kind)
	}

	t, err = time.Parse("20060102T150405", strings.TrimSuffix(v, "Z"))

	return t, false, err
}

// zone is where p's wall clock is: its TZID, or the calendar's zone.
func (p prop) zone() (*time.Location, error) {
	if tz, ok := p.params["TZID"]; ok {
		return zone(tz)
	}

	if p.floating == nil || *p.floating == nil {
		return nil, errors.New("a time without a zone, in a calendar without X-WR-TIMEZONE")
	}

	return *p.floating, nil
}

// zone is the IANA zone name; "" and "Local" would be UTC and the server's
// own zone, not one the calendar named.
func zone(name string) (*time.Location, error) {
	l, err := time.LoadLocation(name)
	if err != nil || name == "" || name == "Local" {
		return nil, fmt.Errorf("TZID %q unknown", name)
	}

	return l, nil
}

// wall is the time loc's clock shows clock's date and time (clock in UTC),
// read as RFC 5545 3.3.5 says: a time the clock skips at a DST change is on
// the offset from before it (ok false), a time it shows twice is the first.
func wall(clock time.Time, loc *time.Location) (t time.Time, ok bool) {
	// The offsets either side of any change that day.
	_, before := clock.Add(-24 * time.Hour).In(loc).Zone()
	_, after := clock.Add(24 * time.Hour).In(loc).Zone()

	for _, off := range []int{before, after} {
		c := clock.Add(-time.Duration(off) * time.Second).In(loc)
		if naive(c).Equal(clock) && (!ok || c.Before(t)) {
			t, ok = c, true
		}
	}

	if !ok {
		return clock.Add(-time.Duration(before) * time.Second).In(loc), false
	}

	return t, true
}

// naive is t's date and time on its own clock, as a time in UTC.
func naive(t time.Time) time.Time {
	y, mo, d := t.Date()
	h, mi, s := t.Clock()

	return time.Date(y, mo, d, h, mi, s, t.Nanosecond(), time.UTC)
}

// dur is an RFC 5545 duration. Its days and weeks are the calendar's, a
// DST day 23 or 25 hours; its hours, minutes and seconds are exact (3.3.6).
type dur struct {
	days  int
	clock time.Duration
}

// after is t and d: the days on t's own clock, then the rest.
func (d dur) after(t time.Time) time.Time {
	if d.days != 0 {
		t, _ = wall(naive(t).AddDate(0, 0, d.days), t.Location())
	}

	return t.Add(d.clock)
}

// duration reads an RFC 5545 duration, "PT3H", "P1D", "P2W", "P1DT2H30M":
// a week alone, or days, then T and hours, minutes and seconds, each once,
// in that order and without a gap. A negative one is refused.
func duration(s string) (dur, error) {
	bad := fmt.Errorf("duration %q", s)

	rest, ok := strings.CutPrefix(strings.TrimPrefix(s, "+"), "P")
	if !ok || rest == "" {
		return dur{}, bad
	}

	// Each unit at most once also bounds the sum within time.Duration's
	// range.
	const (
		order = "WDTHMS"
		week  = 0
		day   = 1
		tee   = 2
	)

	clock := [len(order)]time.Duration{tee + 1: time.Hour, time.Minute, time.Second}

	var (
		d dur
		// last is the index in order of the unit read last.
		last = -1
		// from is where the number being read starts.
		from int
	)

	for i := range len(rest) {
		if rest[i] >= '0' && rest[i] <= '9' {
			continue
		}

		k := strings.IndexByte(order, rest[i])

		switch {
		case k <= last, last == week, k > tee && last < tee, last > tee && k != last+1:
			return dur{}, bad
		case k == tee:
			if i != from {
				return dur{}, bad
			}

			last, from = k, i+1

			continue
		}

		n, err := strconv.Atoi(rest[from:i])
		if err != nil || n > 1e5 {
			return dur{}, bad
		}

		switch k {
		case week:
			d.days = 7 * n
		case day:
			d.days = n
		default:
			d.clock += time.Duration(n) * clock[k]
		}

		last, from = k, i+1
	}

	if from != len(rest) || last == tee {
		return dur{}, bad
	}

	return d, nil
}
