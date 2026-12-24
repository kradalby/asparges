package booking

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kradalby/asparges/site"
)

// MinMonths is how far ahead the calendar always goes, this month included.
const MinMonths = 12

// Calendar is the booking calendar as the site shows it: today's month to
// Last. The zero Calendar is "no calendar".
type Calendar struct {
	// Unavailable is a calendar the site has but may not show: never read
	// whole, or not recently enough (Feed.Shown).
	Unavailable bool

	Taken Days
	Today site.Date
	// Last is the end of the month of the last booking, or of MinMonths
	// from today if that is later. The feed lists bookings, not free days:
	// past the last booking nothing says the farm is taking any, so the
	// calendar does not call those days free.
	Last site.Date

	// Read is when the feed was read; Expires says until when that counts.
	Read time.Time
	// Left is the time from now, when the calendar was made, to Expires:
	// for a clock that cannot be compared with the server's.
	Left time.Duration
}

// NewCalendar is the calendar of taken, read from the feed at read, as it
// is at now; nil taken is no calendar.
func NewCalendar(taken Days, read, now time.Time) Calendar {
	if taken == nil {
		return Calendar{}
	}

	today := site.Today(now)
	last := today.MonthStart(MinMonths).AddDays(-1)
	for d := range taken {
		if end := d.MonthStart(1).AddDays(-1); end.After(last) {
			last = end
		}
	}

	return Calendar{Taken: taken, Today: today, Last: last, Read: read, Left: read.Add(MaxAge).Sub(now)}
}

// Expires is when the taken days stop being current: MaxAge after Read.
func (c Calendar) Expires() time.Time { return c.Read.Add(MaxAge) }

// On reports whether there is a calendar to show.
func (c Calendar) On() bool { return c.Taken != nil && !c.Unavailable }

// First is the first day the calendar covers: the 1st of today's month.
func (c Calendar) First() site.Date { return c.Today.MonthStart(0) }

// Upcoming are the taken days from First to Last, sorted.
func (c Calendar) Upcoming() []site.Date {
	out := slices.SortedFunc(maps.Keys(c.Taken), site.Date.Compare)
	return slices.DeleteFunc(out, func(d site.Date) bool { return d.Before(c.First()) || d.After(c.Last) })
}

// Weekend is Friday to Sunday.
type Weekend struct {
	Friday site.Date
	// Free is Friday, Saturday and Sunday: not taken.
	Free [3]bool
}

// AllFree reports whether no day of the weekend is taken.
func (w Weekend) AllFree() bool { return w.Free == [3]bool{true, true, true} }

// Dates is "13.–15. november", or "30. april – 2. mai" across a month.
func (w Weekend) Dates() string {
	sun := w.Friday.AddDays(2)
	if w.Friday.Month != sun.Month {
		return site.DayMonth(w.Friday) + " – " + site.DayMonth(sun)
	}

	return strconv.Itoa(w.Friday.Day) + ".–" + site.DayMonth(sun)
}

// Status is "Ledig", "Opptatt", or the free days: "Ledig fredag og søndag".
func (w Weekend) Status() string {
	var free []string

	for i, f := range w.Free {
		if f {
			free = append(free, [3]string{"fredag", "lørdag", "søndag"}[i])
		}
	}

	switch len(free) {
	case 0:
		return "Opptatt"
	case 3:
		return "Ledig"
	}

	return "Ledig " + strings.Join(free, " og ")
}

// WeekendMonths is a month's weekends, or a run of months From to To whose
// weekends are all free (Weekends then empty).
type WeekendMonths struct {
	From, To site.Date
	Weekends []Weekend
}

// Folded reports whether m is a run of free months.
func (m WeekendMonths) Folded() bool { return len(m.Weekends) == 0 }

// Name is "November 2026", or "Januar – mars 2027" for a folded run.
func (m WeekendMonths) Name() string { return MonthRange(m.From, m.To) }

// WeekendsAhead are the weekends of the next months months, from the one
// under way, by the month of their Saturday (the one under way in this
// month's). Two or more months in a row with every weekend free are folded
// into one.
func (c Calendar) WeekendsAhead(months int) []WeekendMonths {
	fri := c.Today
	for fri.Weekday() != time.Friday {
		fri = fri.AddDays(-1)
	}

	if fri.AddDays(2).Before(c.Today) {
		fri = fri.AddDays(7)
	}

	byMonth := make([]WeekendMonths, months)
	for i := range byMonth {
		byMonth[i].From = c.First().MonthStart(i)
		byMonth[i].To = byMonth[i].From
	}

	for ; ; fri = fri.AddDays(7) {
		// A weekend under way whose Saturday was last month is this
		// month's: its Sunday is still to come.
		i := max(0, c.First().MonthsUntil(fri.AddDays(1)))
		if i >= months {
			break
		}

		// A day of it already gone, or past Last, is no more free than a
		// taken one.
		w := Weekend{Friday: fri}
		for j := range w.Free {
			d := fri.AddDays(j)
			w.Free[j] = !c.Taken[d] && !d.Before(c.Today) && !d.After(c.Last)
		}

		byMonth[i].Weekends = append(byMonth[i].Weekends, w)
	}

	// This month after its last weekend: no weekends, not all of them free.
	byMonth = slices.DeleteFunc(byMonth, func(m WeekendMonths) bool { return len(m.Weekends) == 0 })

	free := func(m WeekendMonths) bool {
		return !slices.ContainsFunc(m.Weekends, func(w Weekend) bool { return !w.AllFree() })
	}

	var out []WeekendMonths

	for i := 0; i < len(byMonth); {
		j := i
		for j < len(byMonth) && free(byMonth[j]) {
			j++
		}

		if j-i >= 2 {
			out = append(out, WeekendMonths{From: byMonth[i].From, To: byMonth[j-1].From})
			i = j

			continue
		}

		out = append(out, byMonth[i])
		i++
	}

	return out
}

// MonthRange names the months from's to to's: "November 2026", "April –
// juni 2027", "November 2026 – januar 2027".
func MonthRange(from, to site.Date) string {
	name := func(d site.Date) string { return site.MonthName(d.Month) }
	first := strings.ToUpper(name(from)[:1]) + name(from)[1:]

	switch {
	case from.Year == to.Year && from.Month == to.Month:
		return fmt.Sprintf("%s %d", first, from.Year)
	case from.Year == to.Year:
		return fmt.Sprintf("%s – %s %d", first, name(to), to.Year)
	}

	return fmt.Sprintf("%s %d – %s %d", first, from.Year, name(to), to.Year)
}

// Long is how much of a day bookings must cover to take it: a one-hour
// viewing must not make a free day look booked.
const Long = 6 * time.Hour

// Days are the days in Oslo the venue is taken. A nil Days is "no
// calendar"; an empty one is a calendar with every day free.
type Days map[site.Date]bool

// taken applies the rule to spans, counting only days from first to last:
//
//   - A day is taken when bookings cover Long or more of it, midnight to
//     midnight in Oslo (a DST day has 23 or 25 hours); hours booked twice
//     count once.
//   - A booking of Long or more that covers none of its days that much by
//     itself, an evening party from 20:00 to 03:00 say, takes the day it
//     starts on, whatever other bookings take.
//
// Friday 10:00 to Sunday 17:00 takes all three days (14, 24 and 17 hours);
// Friday 18:00 to Saturday 02:00 takes Friday only.
func taken(spans []span, first, last site.Date) Days {
	lo := midnight(first, 0)
	hi := midnight(last, 1)

	clipped := make([]span, 0, len(spans))
	for _, s := range spans {
		s.start, s.end = later(s.start, lo), earlier(s.end, hi)
		if s.end.After(s.start) {
			clipped = append(clipped, s)
		}
	}

	slices.SortFunc(clipped, func(a, b span) int { return a.start.Compare(b.start) })

	var merged []span
	for _, s := range clipped {
		if n := len(merged); n > 0 && !s.start.After(merged[n-1].end) {
			merged[n-1].end = later(merged[n-1].end, s.end)
			continue
		}

		merged = append(merged, s)
	}

	// The spans are disjoint and inside the window, so this walks each day
	// of the window at most once per span that touches it.
	covered := map[site.Date]time.Duration{}
	for _, s := range merged {
		for d := site.DateOf(s.start.In(site.Oslo)); ; d = next(d) {
			from, to := midnight(d, 0), midnight(d, 1)
			if !from.Before(s.end) {
				break
			}

			covered[d] += earlier(s.end, to).Sub(later(s.start, from))
		}
	}

	out := Days{}
	for d, c := range covered {
		if c >= Long {
			out[d] = true
		}
	}

	// Each booking whole, not merged or clipped: a neighbour or the window's
	// edge must not change which day it takes. Past its second midnight a
	// booking covers the day between whole, so two days tell.
	for _, s := range spans {
		d := site.DateOf(s.start.In(site.Oslo))
		own := earlier(s.end, midnight(d, 1)).Sub(s.start)
		after := earlier(s.end, midnight(d, 2)).Sub(midnight(d, 1))

		if s.end.Sub(s.start) >= Long && own < Long && after < Long && !d.Before(first) && !d.After(last) {
			out[d] = true
		}
	}

	return out
}

// midnight is the start of the day plus days after d, in Oslo.
func midnight(d site.Date, days int) time.Time {
	return time.Date(d.Year, d.Month, d.Day+days, 0, 0, 0, 0, site.Oslo)
}

func next(d site.Date) site.Date { return site.DateOf(midnight(d, 1)) }

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}

	return b
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}

	return b
}
