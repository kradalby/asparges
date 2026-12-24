package booking

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kradalby/asparges/site"
)

// feed wraps VEVENT bodies in a calendar in Oslo, with CRLF as Google
// sends it.
func feed(events ...string) string {
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nX-WR-TIMEZONE:Europe/Oslo\r\n")

	for _, e := range events {
		b.WriteString("BEGIN:VEVENT\r\n" + strings.ReplaceAll(strings.TrimSpace(e), "\n", "\r\n") + "\r\nEND:VEVENT\r\n")
	}

	b.WriteString("END:VCALENDAR\r\n")

	return b.String()
}

func day(s string) site.Date {
	d, err := site.ParseDate(s)
	if err != nil {
		panic(err)
	}

	return d
}

// The tests' window, 2026–2028.
var lo, hi = midnight(day("2026-01-01"), 0), midnight(day("2028-12-31"), 1)

func parseAll(ics string) ([]span, int, error) {
	return parse(strings.NewReader(ics), lo, hi)
}

// takenIn parses ics and returns the taken days of 2026–2028, sorted.
func takenIn(t *testing.T, ics string) []string {
	t.Helper()

	spans, _, err := parseAll(ics)
	require.NoError(t, err)

	days := taken(spans, day("2026-01-01"), day("2028-12-31"))

	out := make([]string, 0, len(days))
	for d := range days {
		out = append(out, d.String())
	}

	if len(out) == 0 {
		return nil
	}

	slices.Sort(out)

	return out
}

func TestGoogleFeed(t *testing.T) {
	f, err := os.Open("testdata/google.ics")
	require.NoError(t, err)

	defer f.Close()

	spans, bookings, err := parse(f, lo, hi)
	require.NoError(t, err)
	require.Len(t, spans, 82)
	require.Equal(t, 82, bookings)

	days := taken(spans, day("2026-01-01"), day("2028-12-31"))

	// A whole weekend, Friday 10:00 to Sunday 17:00.
	for _, d := range []string{"2026-09-11", "2026-09-12", "2026-09-13"} {
		assert.True(t, days[day(d)], d)
	}

	// Monday 16:00–21:00 is five hours: a meeting, not a booking.
	assert.False(t, days[day("2026-09-21")])
	// Four one-hour slots on a Thursday.
	assert.False(t, days[day("2026-09-17")])
}

func TestTakenRule(t *testing.T) {
	tests := []struct {
		name   string
		events []string
		want   []string
	}{
		{
			name:   "weekend",
			events: []string{"DTSTART;TZID=Europe/Oslo:20270611T100000\nDTEND;TZID=Europe/Oslo:20270613T170000"},
			want:   []string{"2027-06-11", "2027-06-12", "2027-06-13"},
		},
		{
			name:   "party past midnight takes the evening",
			events: []string{"DTSTART:20270611T180000\nDTEND:20270612T020000"},
			want:   []string{"2027-06-11"},
		},
		{
			name:   "long party with no six hours on either day takes its first",
			events: []string{"DTSTART:20270611T200000\nDTEND:20270612T030000"},
			want:   []string{"2027-06-11"},
		},
		{
			name: "another booking's day does not free the party's evening",
			events: []string{
				"DTSTART:20270611T200000\nDTEND:20270612T030000",
				"DTSTART:20270612T120000\nDTEND:20270612T180000",
			},
			want: []string{"2027-06-11", "2027-06-12"},
		},
		{
			name: "nor does the clean-up straight after it",
			events: []string{
				"DTSTART:20270611T200000\nDTEND:20270612T030000",
				"DTSTART:20270612T030000\nDTEND:20270612T120000",
			},
			want: []string{"2027-06-11", "2027-06-12"},
		},
		{
			name:   "a party over the window's last midnight",
			events: []string{"DTSTART:20281231T200000\nDTEND:20290101T030000"},
			want:   []string{"2028-12-31"},
		},
		{
			name:   "long night mostly after midnight",
			events: []string{"DTSTART:20270611T230000\nDTEND:20270612T070000"},
			want:   []string{"2027-06-12"},
		},
		{
			name:   "one-hour meeting",
			events: []string{"DTSTART:20270614T100000\nDTEND:20270614T110000"},
		},
		{
			name: "two short bookings that add up",
			events: []string{
				"DTSTART:20270614T090000\nDTEND:20270614T120000",
				"DTSTART:20270614T150000\nDTEND:20270614T180000",
			},
			want: []string{"2027-06-14"},
		},
		{
			name: "the same hours twice count once",
			events: []string{
				"DTSTART:20270614T090000\nDTEND:20270614T140000",
				"DTSTART:20270614T090000\nDTEND:20270614T140000",
			},
		},
		{
			name:   "all-day event",
			events: []string{"DTSTART;VALUE=DATE:20270614\nDTEND;VALUE=DATE:20270616"},
			want:   []string{"2027-06-14", "2027-06-15"},
		},
		{
			name:   "all-day event without an end is one day",
			events: []string{"DTSTART;VALUE=DATE:20270614"},
			want:   []string{"2027-06-14"},
		},
		{
			name:   "all-day event over the spring DST change",
			events: []string{"DTSTART;VALUE=DATE:20270327\nDURATION:P2D"},
			want:   []string{"2027-03-27", "2027-03-28"},
		},
		{
			// Midnight to 06:00 on the spring-forward day is five hours.
			name:   "short DST night",
			events: []string{"DTSTART;TZID=Europe/Oslo:20270328T000000\nDTEND;TZID=Europe/Oslo:20270328T060000"},
		},
		{
			// Midnight to 05:00 on the fall-back day is six hours.
			name:   "long DST night",
			events: []string{"DTSTART;TZID=Europe/Oslo:20271031T000000\nDTEND;TZID=Europe/Oslo:20271031T050000"},
			want:   []string{"2027-10-31"},
		},
		{
			name:   "UTC times are read in Oslo",
			events: []string{"DTSTART:20270614T220000Z\nDTEND:20270615T060000Z"},
			want:   []string{"2027-06-15"},
		},
		{
			name:   "duration",
			events: []string{"DTSTART:20270614T100000\nDURATION:PT6H"},
			want:   []string{"2027-06-14"},
		},
		{
			name:   "cancelled",
			events: []string{"DTSTART:20270614T100000\nDTEND:20270614T200000\nSTATUS:CANCELLED"},
		},
		{
			name:   "an alarm's properties are not the event's",
			events: []string{"DTSTART:20270614T100000\nDTEND:20270614T200000\nBEGIN:VALARM\nDTSTART:20270101T000000\nEND:VALARM"},
			want:   []string{"2027-06-14"},
		},
		{
			name:   "outside the window",
			events: []string{"DTSTART;VALUE=DATE:00010101\nDTEND;VALUE=DATE:99991231"},
			want:   nil, // checked by count below
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := takenIn(t, feed(tt.events...))
			if tt.name == "outside the window" {
				assert.Len(t, got, 3*365+1)
				return
			}

			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFoldedLines(t *testing.T) {
	ics := "BEGIN:VCALENDAR\r\nX-WR-TIMEZONE:Europe/Oslo\r\nBEGIN:VEVENT\r\nDTSTART;TZID=\"Europe/\r\n Oslo\":2027061\r\n\t4T100000\r\nDTEND:20270614T\r\n 200000\r\nEND:VEVENT\r\nEND:VCALENDAR"
	assert.Equal(t, []string{"2027-06-14"}, takenIn(t, ics))
}

// A semicolon or colon in a quoted parameter is the parameter's, and blank
// lines after the calendar are nothing.
func TestQuotedParameters(t *testing.T) {
	ics := feed("DTSTART:20270614T100000\nDTEND:20270614T200000\nORGANIZER;CN=\"Gården; låven: fjøset\":mailto:a@b.no") + "\r\n\r\n"
	assert.Equal(t, []string{"2027-06-14"}, takenIn(t, ics))

	// Parameters that are not, on lines the reader does not use, as
	// iCloud's X-APPLE-STRUCTURED-LOCATION.
	ics = feed("DTSTART:20270614T100000\nDTEND:20270614T200000\nX-APPLE-STRUCTURED-LOCATION;X-TITLE;X-TITLE=a:geo:1,2\nATTENDEE;CN=a;CN=b:mailto:a@b.no")
	assert.Equal(t, []string{"2027-06-14"}, takenIn(t, ics))
}

// An all-day event's length in less than whole days takes the days it
// reaches into, at least its first: Yahoo writes DTEND on its DTSTART,
// Apple DURATION:PT0S.
func TestShortDays(t *testing.T) {
	for ev, want := range map[string][]string{
		"DTSTART;VALUE=DATE:20270614\nDTEND;VALUE=DATE:20270614": {"2027-06-14"},
		"DTSTART;VALUE=DATE:20270614\nDURATION:PT0S":             {"2027-06-14"},
		"DTSTART;VALUE=DATE:20270614\nDURATION:PT2H":             {"2027-06-14"},
		"DTSTART;VALUE=DATE:20270614\nDURATION:P1DT1H":           {"2027-06-14", "2027-06-15"},
		// The spring day is 23 hours: 24 reach 01:00 on Monday.
		"DTSTART;VALUE=DATE:20270328\nDURATION:PT24H": {"2027-03-28", "2027-03-29"},
		// The autumn day is 25: 24 end on it.
		"DTSTART;VALUE=DATE:20271031\nDURATION:PT24H": {"2027-10-31"},
	} {
		assert.Equal(t, want, takenIn(t, feed(ev)), ev)
	}
}

// Every event dated without a guess, or the read fails and says which.
func TestUncertainEventsFailTheRead(t *testing.T) {
	for name, ev := range map[string]string{
		"unknown zone":          "UID:z\nDTSTART;TZID=W. Europe Standard Time:20270614T100000\nDTEND;TZID=W. Europe Standard Time:20270614T160000",
		"not a date":            "UID:z\nDTSTART:not a date\nDTEND:20270614T200000",
		"no such month":         "UID:z\nDTSTART:20271399T100000\nDTEND:20270614T200000",
		"no start":              "UID:z\nDTEND:20270614T200000",
		"ends before it starts": "UID:z\nDTSTART:20270614T200000\nDTEND:20270614T100000",
		"bad duration":          "UID:z\nDTSTART:20270614T100000\nDURATION:P1Y",
		"negative duration":     "UID:z\nDTSTART:20270614T100000\nDURATION:-PT6H",
		"day and time mixed":    "UID:z\nDTSTART;VALUE=DATE:20270614\nDTEND:20270615T100000",
		"markup":                "UID:z\n<script>alert(1)</script>",
		// A damaged end left out would make the booking an instant.
		"a line that is no line": "UID:z\nDTSTART:20270614T100000\nDTEND20270614T200000",
		"a parameter not one":    "UID:z\nDTSTART;TZID:20270614T100000\nDTEND:20270614T200000",
		"a parameter twice":      "UID:z\nDTSTART;TZID=Europe/Oslo;TZID=UTC:20270614T100000\nDTEND:20270614T200000",
		"DTEND twice":            "UID:z\nDTSTART:20270614T100000\nDTEND:20270614T200000\nDTEND:20270614T110000",
		"DTSTART twice":          "UID:z\nDTSTART:20270614T100000\nDTSTART:20270615T100000\nDTEND:20270615T200000",
		"STATUS twice":           "UID:z\nDTSTART:20270614T100000\nDTEND:20270614T200000\nSTATUS:CANCELLED\nSTATUS:CONFIRMED",
		"DTEND and DURATION":     "UID:z\nDTSTART:20270614T100000\nDTEND:20270614T200000\nDURATION:PT1H",
		"UTC with a zone":        "UID:z\nDTSTART;TZID=Europe/Oslo:20270614T100000Z\nDTEND:20270614T200000Z",
		"the server's zone":      "UID:z\nDTSTART;TZID=Local:20270614T100000\nDTEND;TZID=Local:20270614T200000",
		"an empty zone":          "UID:z\nDTSTART;TZID=:20270614T100000\nDTEND;TZID=:20270614T200000",
		"a time as a day":        "UID:z\nDTSTART;VALUE=DATE-TIME:20270614\nDTEND;VALUE=DATE-TIME:20270615",
		"two stood in for":       "UID:z\nRECURRENCE-ID:20270615T100000,20270622T100000\nDTSTART:20270614T100000\nDTEND:20270614T200000\nSTATUS:CANCELLED",
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := parseAll(feed("UID:ok\nDTSTART:20270615T100000\nDTEND:20270615T200000", ev))
			require.ErrorIs(t, err, errUnreadable)
			assert.Contains(t, err.Error(), "event UID z")
		})
	}

	// A time without a zone needs the calendar's.
	_, _, err := parseAll(strings.Replace(feed("DTSTART:20270615T100000\nDTEND:20270615T200000"), "X-WR-TIMEZONE:Europe/Oslo\r\n", "", 1))
	require.ErrorIs(t, err, errUnreadable)
	assert.Contains(t, err.Error(), "event 1")
}

func TestJunk(t *testing.T) {
	refused := map[string]string{
		"empty":     "",
		"html":      "<!DOCTYPE html>\n<html><head><meta charset=\"utf-8\"></head><body>Not found</body></html>",
		"cut off":   strings.TrimSuffix(feed("DTSTART:20270614T100000\nDTEND:20270614T200000"), "END:VCALENDAR\r\n"),
		"stray end": "BEGIN:VCALENDAR\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n",
		"huge line": "BEGIN:VCALENDAR\r\nX-JUNK:" + strings.Repeat("x", maxLine+1) + "\r\nEND:VCALENDAR\r\n",
		"huge fold": "BEGIN:VCALENDAR\r\nX-JUNK:x" + strings.Repeat("\r\n "+strings.Repeat("x", 1000), maxLine/1000+1) + "\r\nEND:VCALENDAR\r\n",
		// Whole, then a second one cut off: its events would be lost.
		"a second calendar": feed("DTSTART:20270614T100000\nDTEND:20270614T200000") + "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nDTSTART:20270615T100000Z\r\n",
		"nested calendar":   strings.Replace(feed("DTSTART:20270614T100000\nDTEND:20270614T200000"), "BEGIN:VEVENT", "BEGIN:VCALENDAR\r\nBEGIN:VEVENT", 1),
		"event in an event": strings.Replace(feed("DTSTART:20270614T100000\nDTEND:20270614T200000"), "DTSTART", "BEGIN:VEVENT\r\nEND:VEVENT\r\nDTSTART", 1),
		"not a line":        strings.Replace(feed(), "VERSION:2.0", "VERSION 2.0", 1),
		"the server's zone": strings.Replace(feed(), "Europe/Oslo", "Local", 1),
		"two zones":         strings.Replace(feed(), "X-WR-TIMEZONE:Europe/Oslo", "X-WR-TIMEZONE:Europe/Oslo\r\nX-WR-TIMEZONE:UTC", 1),

		// Broken parameters are let by only inside the calendar.
		"a broken line after it":  feed("DTSTART:20270614T100000\nDTEND:20270614T200000") + "X-JUNK;X:y\r\n",
		"a broken line before it": "X-JUNK;X:y\r\n" + feed("DTSTART:20270614T100000\nDTEND:20270614T200000"),
		// An event satisfies "some bookings"; the busy time is elsewhere.
		"busy time": strings.Replace(feed("DTSTART:20270614T100000\nDTEND:20270614T200000"), "END:VCALENDAR",
			"BEGIN:VFREEBUSY\r\nFREEBUSY:20270615T080000Z/20270615T170000Z\r\nEND:VFREEBUSY\r\nEND:VCALENDAR", 1),
	}

	for name, body := range refused {
		t.Run(name, func(t *testing.T) {
			_, _, err := parseAll(body)
			require.Error(t, err)
		})
	}

	// Bookings are counted; cancelled events are none.
	spans, bookings, err := parseAll(feed(
		"DTSTART:20270615T100000\nDTEND:20270615T200000",
		"DTSTART:20270616T100000\nDTEND:20270616T200000\nSTATUS:CANCELLED",
	))
	require.NoError(t, err)
	assert.Equal(t, 1, bookings)
	require.Len(t, spans, 1)
	assert.Equal(t, time.Date(2027, 6, 15, 10, 0, 0, 0, site.Oslo), spans[0].start)
}

func TestDuration(t *testing.T) {
	for in, want := range map[string]dur{
		"PT6H":      {clock: 6 * time.Hour},
		"P1D":       {days: 1},
		"P2W":       {days: 14},
		"P1DT2H30M": {days: 1, clock: 2*time.Hour + 30*time.Minute},
		"+PT90S":    {clock: 90 * time.Second},
		"PT1H0M1S":  {clock: time.Hour + time.Second},
		"P1DT1M":    {days: 1, clock: time.Minute},
		"PT5S":      {clock: 5 * time.Second},
	} {
		got, err := duration(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}

	// A unit out of order or twice is refused: summed, enough of them pass
	// time.Duration's range and a long booking reads as a short one. The
	// last, a line's worth of digits, is read once, not copied a digit at a
	// time.
	for _, in := range []string{
		"", "P", "PT", "P1DT", "P1M", "P1H", "PT1D", "PT6", "-PT1H", "P1X", "PT99999999H",
		"PT3H3H", "PT1S1H", "P1DT1HT1M", "P1W1D", "P1D1W", "P1W2W", "P1DT1H1D", "PT1HT", "PT1H1S", "P1DT2H30S",
		"PT" + strings.Repeat("99999H", 30),
		"PT" + strings.Repeat("9", maxLine) + "H",
	} {
		_, err := duration(in)
		assert.Error(t, err, in)
	}
}

// RFC 5545 3.3.5 and 3.3.6 at Oslo's DST changes: a time the clock skips
// is on the offset before it, a time it shows twice is the first, and a
// day of a duration is the calendar's, 23 or 25 hours.
func TestDST(t *testing.T) {
	start := func(ev string) time.Time {
		spans, _, err := parseAll(feed(ev))
		require.NoError(t, err)
		require.Len(t, spans, 1)

		return spans[0].start
	}

	utc := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		require.NoError(t, err)

		return v
	}

	assert.Equal(t, utc("2027-03-28T01:30:00Z"), start("DTSTART;TZID=Europe/Oslo:20270328T023000").UTC(), "skipped")
	assert.Equal(t, utc("2027-10-31T00:30:00Z"), start("DTSTART;TZID=Europe/Oslo:20271031T023000").UTC(), "twice")

	// Saturday 05:30 plus a day is Sunday 05:30, six and a half hours into
	// the 25-hour Sunday; plus 24 hours is 04:30, five and a half.
	assert.Equal(t, []string{"2027-10-30", "2027-10-31"},
		takenIn(t, feed("DTSTART;TZID=Europe/Oslo:20271030T053000\nDURATION:P1D")))
	assert.Equal(t, []string{"2027-10-30"},
		takenIn(t, feed("DTSTART;TZID=Europe/Oslo:20271030T053000\nDURATION:PT24H")))
}

// The reader refuses what it cannot read; it must never panic on it. Feed
// refuses a panic too, but a fuzz run finds the input that set it off.
func FuzzParse(f *testing.F) {
	for _, name := range []string{"testdata/google.ics", "testdata/google-repeats.ics"} {
		b, err := os.ReadFile(name)
		require.NoError(f, err)
		f.Add(b)
	}

	f.Fuzz(func(_ *testing.T, b []byte) {
		if spans, _, err := parse(bytes.NewReader(b), lo, hi); err == nil {
			taken(spans, day("2026-01-01"), day("2028-12-31"))
		}
	})
}
