package site

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

var norwegianMonths = [...]string{
	"januar", "februar", "mars", "april", "mai", "juni",
	"juli", "august", "september", "oktober", "november", "desember",
}

// MonthName is m in Norwegian, lowercase: "juni".
func MonthName(m time.Month) string { return norwegianMonths[m-1] }

// DayMonth is d without its year: "12. juni".
func DayMonth(d Date) string { return dayMonth(d) }

// NorwegianDate is d as the site writes it: "1. desember 2025".
func NorwegianDate(d Date) string {
	return dayMonth(d) + " " + strconv.Itoa(d.Year)
}

func dayMonth(d Date) string {
	return fmt.Sprintf("%d. %s", d.Day, norwegianMonths[d.Month-1])
}

// Days names the event's day, or its first and last: "14.–15. november
// 2026", "31. oktober – 29. november 2026" for a course. Titles and search
// results show it, so a course is not read as over after its first day.
func (e Event) Days() string {
	r := span{e.Start, e.LastDay()}
	return r.text() + " " + strconv.Itoa(r.to.Year)
}

// span is a run of consecutive days; from and to are the same for one day.
type span struct{ from, to Date }

func (e Event) run() span {
	if end := e.end(); end.After(e.Start) {
		return span{e.Start, end}
	}

	return span{e.Start, e.Start}
}

// text is the span without the year of its last day: "14.–15. november",
// "31. desember 2026 – 1. januar".
func (s span) text() string {
	switch {
	case s.from == s.to:
		return dayMonth(s.from)
	case s.from.Year != s.to.Year:
		return NorwegianDate(s.from) + " – " + dayMonth(s.to)
	case s.from.Month != s.to.Month:
		return dayMonth(s.from) + " – " + dayMonth(s.to)
	}

	return strconv.Itoa(s.from.Day) + ".–" + dayMonth(s.to)
}

// DateLabel is the bold word in front of DateLine.
func (e Event) DateLabel() string {
	if len(e.ExtraDates) > 0 {
		return "Datoer:"
	}

	return "Dato:"
}

// DateLine is the event's when-and-where sentence: its days, then the hours
// of each, as in "14.–15. november 2026 kl. 12.00–16.00 på Aspargesgården",
// or for a course "31. oktober, 28. november og 29. november 2026 kl.
// 10.00–15.00 på Aspargesgården". A run of days with extra days after it
// names both: "5.–6. januar og 2. februar 2026". A year is written once,
// after the last day in it.
func (e Event) DateLine() string {
	if e.Start.IsZero() {
		return ""
	}

	r := e.run()
	spans := []span{r}

	for _, d := range e.days() {
		if d.Before(r.from) || d.After(r.to) {
			spans = append(spans, span{d, d})
		}
	}

	slices.SortFunc(spans, func(a, b span) int { return a.from.Compare(b.from) })

	return dayList(spans) + hours(e.StartTime, e.EndTime) + " på Aspargesgården"
}

// dayList is sorted spans as "28. desember 2026, 4.–5. januar og 11. januar
// 2027".
func dayList(spans []span) string {
	var b strings.Builder

	for i, s := range spans {
		switch {
		case i == 0:
		case i == len(spans)-1:
			b.WriteString(" og ")
		default:
			b.WriteString(", ")
		}

		b.WriteString(s.text())

		if i == len(spans)-1 || spans[i+1].from.Year != s.to.Year {
			b.WriteString(" " + strconv.Itoa(s.to.Year))
		}
	}

	return b.String()
}

// hours is " kl. 12.00–15.00", " kl. 12.00", " til kl. 15.00" or "" for
// HH:MM clocks.
func hours(from, to string) string {
	dot := func(clock string) string { return strings.Replace(clock, ":", ".", 1) }

	switch {
	case from != "" && to != "":
		return " kl. " + dot(from) + "–" + dot(to)
	case from != "":
		return " kl. " + dot(from)
	case to != "":
		return " til kl. " + dot(to)
	}

	return ""
}
