package pages

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kradalby/kra/golden"

	"github.com/kradalby/asparges/booking"
	"github.com/kradalby/asparges/site"
)

// Without the calendar (not configured, or never read) the page has no
// calendar section at all.
func TestKontakt(t *testing.T) {
	got := Kontakt(testSite).Render()
	golden.HTML(t, "kontakt", got)
	require.NotContains(t, got, "kalender")
	require.NotContains(t, got, "<iframe")
}

// A calendar the site may not vouch for is a sentence and the number to
// call: no months, no list, no app.
func TestKontaktCalendarUnavailable(t *testing.T) {
	s := testSite
	s.Calendar = booking.Calendar{Unavailable: true}

	got := Kontakt(s).Render()
	require.Contains(t, got, "Kalenderen er ikke tilgjengelig akkurat nå. Ring")
	require.Contains(t, got, `href="tel:+4790919812"`)
	require.NotContains(t, got, "<table")
	require.NotContains(t, got, "data-calendar")
	require.NotContains(t, got, "calendar.js")
	require.NotContains(t, got, "Helgene det neste året")
}

// calendarRead is when TestKontaktCalendar's feed was read.
var calendarRead = time.Date(2026, 11, 11, 14, 5, 0, 0, site.Oslo)

func TestKontaktCalendar(t *testing.T) {
	s := testSite
	s.Calendar = booking.NewCalendar(booking.Days{
		date("2026-11-13"): true, date("2026-11-14"): true, date("2026-11-15"): true,
		date("2026-12-05"): true, date("2027-06-12"): true,
	}, calendarRead, calendarRead.Add(10*time.Minute))

	got := Kontakt(s).Render()
	golden.HTML(t, "kontakt-calendar", got)

	// Three months drawn, the year's weekends as text, the app loaded.
	require.Contains(t, got, "November 2026 – januar 2027")
	require.Equal(t, 3, strings.Count(got, "<table"))
	require.Contains(t, got, "13.–15. november")
	require.Contains(t, got, "/static/calendar.js")

	// The app's deadline is the read's, on both clocks.
	require.Contains(t, got, fmt.Sprintf(`&quot;expires&quot;:%d,&quot;left&quot;:%d`,
		calendarRead.Add(booking.MaxAge).UnixMilli(), (booking.MaxAge-10*time.Minute).Milliseconds()))
}
