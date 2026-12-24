package booking

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kradalby/asparges/site"
)

func days(ds ...string) Days {
	out := Days{}
	for _, d := range ds {
		out[day(d)] = true
	}

	return out
}

// noon is midday of s in Oslo.
func noon(s string) time.Time { return midnight(day(s), 0).Add(12 * time.Hour) }

func TestCalendarRange(t *testing.T) {
	assert.False(t, NewCalendar(nil, noon("2026-11-11"), noon("2026-11-11")).On())

	// Nothing booked: a year, this month included.
	c := NewCalendar(Days{}, noon("2026-11-11"), noon("2026-11-11"))
	require.True(t, c.On())
	assert.Equal(t, day("2026-11-01"), c.First())
	assert.Equal(t, day("2027-10-31"), c.Last)

	// To the end of the month of the last booking.
	c = NewCalendar(days("2026-09-12", "2026-11-14", "2028-09-02"), noon("2026-11-11"), noon("2026-11-11"))
	assert.Equal(t, day("2028-09-30"), c.Last)
	assert.Equal(t, []string{"2026-11-14", "2028-09-02"}, isos(c.Upcoming()))
}

func isos(ds []site.Date) []string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = d.String()
	}

	return out
}

func TestWeekendsAhead(t *testing.T) {
	c := NewCalendar(days("2026-11-13", "2026-11-14", "2026-11-15", "2026-11-28", "2026-11-29", "2027-04-30"), noon("2026-11-14"), noon("2026-11-14"))
	got := c.WeekendsAhead(MinMonths)

	// The weekend under way comes first; a month whose weekends are all
	// free on either side of a run folds with it.
	require.Len(t, got, 4)
	assert.Equal(t, "November 2026", got[0].Name())
	assert.Equal(t, []string{"13.–15. november", "20.–22. november", "27.–29. november"},
		[]string{got[0].Weekends[0].Dates(), got[0].Weekends[1].Dates(), got[0].Weekends[2].Dates()})
	assert.Equal(t, []string{"Opptatt", "Ledig", "Ledig fredag"},
		[]string{got[0].Weekends[0].Status(), got[0].Weekends[1].Status(), got[0].Weekends[2].Status()})

	assert.True(t, got[1].Folded())
	assert.Equal(t, "Desember 2026 – april 2027", got[1].Name())

	// 30 April – 2 May belongs to May, the month of its Saturday.
	assert.Equal(t, "Mai 2027", got[2].Name())
	assert.Equal(t, "Ledig lørdag og søndag", got[2].Weekends[0].Status())
	assert.Equal(t, "Juni – oktober 2027", got[3].Name())
	assert.True(t, got[3].Folded())
}

// Sunday 1 August 2027: the weekend under way has its Saturday in July,
// and its Sunday, taken, must never be folded into a free August.
func TestWeekendsAheadOnTheFirst(t *testing.T) {
	first := func(taken Days) WeekendMonths {
		return NewCalendar(taken, noon("2027-08-01"), noon("2027-08-01")).WeekendsAhead(2)[0]
	}

	taken := first(days("2027-08-01"))
	require.Equal(t, "August 2027", taken.Name())
	assert.Equal(t, "30. juli – 1. august", taken.Weekends[0].Dates())
	assert.Equal(t, "Opptatt", taken.Weekends[0].Status())

	assert.Equal(t, "Ledig søndag", first(Days{}).Weekends[0].Status())
}

// Monday 30 November 2026: November has no weekend left, which is not
// every one of them free.
func TestWeekendsAheadAfterTheMonthsLast(t *testing.T) {
	got := NewCalendar(days("2026-12-05"), noon("2026-11-30"), noon("2026-11-30")).WeekendsAhead(3)
	require.Len(t, got, 2)
	assert.Equal(t, "Desember 2026", got[0].Name())
	assert.False(t, got[0].Folded())
	assert.Equal(t, "Januar 2027", got[1].Name())
}

// A weekend under way offers only the days left of it.
func TestWeekendUnderWay(t *testing.T) {
	status := func(taken Days, now string) string {
		return NewCalendar(taken, noon(now), noon(now)).WeekendsAhead(1)[0].Weekends[0].Status()
	}

	assert.Equal(t, "Opptatt", status(days("2026-12-13"), "2026-12-13"))
	assert.Equal(t, "Ledig lørdag og søndag", status(Days{}, "2026-12-12"))
}

// The calendar ends Saturday 31 July 2027: its Sunday is not known free.
func TestWeekendPastTheLastDay(t *testing.T) {
	got := NewCalendar(days("2027-07-30"), noon("2026-08-10"), noon("2026-08-10")).WeekendsAhead(MinMonths)
	july := got[len(got)-1]
	require.Equal(t, "Juli 2027", july.Name())
	assert.Equal(t, "Ledig lørdag", july.Weekends[len(july.Weekends)-1].Status())
}

func TestWeekendDates(t *testing.T) {
	assert.Equal(t, "30. april – 2. mai", Weekend{Friday: day("2027-04-30")}.Dates())
	assert.Equal(t, "Ledig fredag og søndag", Weekend{Free: [3]bool{true, false, true}}.Status())
}

func TestMonthRange(t *testing.T) {
	assert.Equal(t, "November 2026", MonthRange(day("2026-11-01"), day("2026-11-01")))
	assert.Equal(t, "April – juni 2027", MonthRange(day("2027-04-01"), day("2027-06-01")))
	assert.Equal(t, "November 2026 – januar 2027", MonthRange(day("2026-11-01"), day("2027-01-01")))
}

// The rule over random bookings near a DST change, each a week's window
// with bookings reaching past both its ends, against the rule worked out
// the slow way. The seed is new each run; a failure names it.
func TestTakenProperties(t *testing.T) {
	seed := rand.Uint64()
	r := rand.New(rand.NewPCG(seed, 0))

	for range 20_000 {
		anchor := day([]string{"2027-03-26", "2027-10-29"}[r.IntN(2)])
		first, last := anchor.AddDays(-2), anchor.AddDays(5)
		spans := randomSpans(r, anchor, 1+r.IntN(6))
		got := taken(spans, first, last)

		fail := func(format string, args ...any) {
			t.Helper()
			t.Fatalf("seed %d: %s\nbookings: %s\ntaken: %v", seed, fmt.Sprintf(format, args...), show(spans), got)
		}

		if want := slowTaken(spans, first, last); !maps.Equal(got, want) {
			fail("the rule takes %v", want)
		}

		shuffled := append([]span(nil), spans...)
		r.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })

		if !maps.Equal(got, taken(shuffled, first, last)) {
			fail("another order gives %v", taken(shuffled, first, last))
		}

		more := append(append([]span(nil), spans...), randomSpans(r, anchor, 1)...)
		for d := range got {
			if !taken(more, first, last)[d] {
				fail("adding %s frees %s", show(more[len(more)-1:]), d)
			}
		}

		wide := taken(spans, first.AddDays(-3), last.AddDays(3))
		maps.DeleteFunc(wide, func(d site.Date, _ bool) bool { return d.Before(first) || d.After(last) })

		if !maps.Equal(got, wide) {
			fail("a wider window gives %v", wide)
		}
	}
}

// randomSpans are n bookings of up to 40 hours from three days before
// anchor to a week after, in half hours, a third of them starting where
// the one before ends.
func randomSpans(r *rand.Rand, anchor site.Date, n int) []span {
	from := midnight(anchor, -3)

	out := make([]span, n)
	for i := range out {
		start := from.Add(time.Duration(r.IntN(10*48)) * 30 * time.Minute)
		if i > 0 && r.IntN(3) == 0 {
			start = out[i-1].end
		}

		out[i] = span{start, start.Add(time.Duration(r.IntN(81)) * 30 * time.Minute)}
	}

	return out
}

// slowTaken is taken's rule counted half hour by half hour, the steps
// randomSpans books in, with no merging or clipping: a day of the window
// is taken when Long of it is in some booking, and a booking of Long that
// has Long of no day to itself takes the day it starts on, if that is in
// the window.
func slowTaken(spans []span, first, last site.Date) Days {
	const slot = 30 * time.Minute

	// cover is how much of day d the spans hold.
	cover := func(d site.Date, spans ...span) time.Duration {
		var c time.Duration

		for at := midnight(d, 0); at.Before(midnight(d, 1)); at = at.Add(slot) {
			if slices.ContainsFunc(spans, func(s span) bool { return !at.Before(s.start) && at.Before(s.end) }) {
				c += slot
			}
		}

		return c
	}

	out := Days{}

	for d := first; !d.After(last); d = d.AddDays(1) {
		if cover(d, spans...) >= Long {
			out[d] = true
		}
	}

	for _, s := range spans {
		start := site.DateOf(s.start.In(site.Oslo))
		if s.end.Sub(s.start) < Long || start.Before(first) || start.After(last) {
			continue
		}

		alone := false
		for d := start; midnight(d, 0).Before(s.end); d = d.AddDays(1) {
			alone = alone || cover(d, s) >= Long
		}

		if !alone {
			out[start] = true
		}
	}

	return out
}

func show(spans []span) string {
	var b strings.Builder
	for _, s := range spans {
		fmt.Fprintf(&b, " %s–%s", s.start.In(site.Oslo).Format("Mon 02 Jan 15:04"), s.end.In(site.Oslo).Format("Mon 02 Jan 15:04"))
	}

	return b.String()
}
