package ui

import (
	"strings"
	"testing"

	"github.com/chasefleming/elem-go"
	"github.com/kradalby/kra/golden"
	"github.com/stretchr/testify/require"
)

var testMonth = BookingMonth{Name: "November 2026", Weeks: [][7]BookingDay{
	{{}, {}, {}, {}, {}, {}, {Day: 1, Past: true, Taken: true}},
	{{Day: 2, Past: true}, {Day: 3, Today: true}, {Day: 4}, {Day: 5}, {Day: 6, Taken: true}, {Day: 7, Taken: true}, {Day: 8}},
}}

func TestBookingCalendar(t *testing.T) {
	cal := BookingCalendar(BookingCalendarProps{
		Phone: "+47 90 91 98 12", Tel: "tel:+4790919812",
		Read:   "3. november 2026 kl. 12.05",
		Range:  "November 2026",
		Months: []BookingMonth{testMonth},
		Edge:   "Kalenderen går til september 2028. Spør oss om datoer etter det.",
		Data: BookingData{
			Today: "2026-11-03", Last: "2028-09-30", Taken: []string{"2026-11-01", "2026-11-06"},
			Phone: "+47 90 91 98 12", Tel: "tel:+4790919812", Expires: 1794410700000, Left: 1200000,
		},
		Weekends:  []BookingWeekendMonth{{Name: "November 2026", Weekends: []BookingWeekend{{Dates: "6.–8. november", Status: "Ledig søndag"}}}},
		ListLabel: "Helgene det neste året",
	})
	golden.HTML(t, "bookingcalendar", cal.Render())

	// The app loads where the calendar is, and only there.
	page := func(body elem.Node) string {
		return Page(PageProps{BaseURL: "https://x.no", Meta: Meta{Title: "x", Path: "/"}}, body).Render()
	}
	require.Contains(t, page(cal), "/static/calendar.js")
	require.NotContains(t, page(elem.P(nil)), "/static/calendar.js")
	require.NotContains(t, page(elem.P(nil)), "refresh")
}

// Without script, the page loads again when the app would stop showing
// the days, less the read interval the server may have kept the page:
// never sooner than minRefresh, a whole second late at most.
func TestBookingCalendarRefresh(t *testing.T) {
	for _, tt := range []struct {
		left int64
		want string
	}{
		{left: 1200000, want: "900"},
		{left: 1200001, want: "901"},
		{left: 300000, want: "30"},
		{left: 2000, want: "30"},
		{left: -5000, want: "30"},
	} {
		got := Page(PageProps{BaseURL: "https://x.no", Meta: Meta{Title: "x", Path: "/"}},
			BookingCalendar(BookingCalendarProps{Data: BookingData{Left: tt.left}})).Render()
		head, _, _ := strings.Cut(got, "</head>")
		require.Contains(t, head, `<noscript><meta content="`+tt.want+`" http-equiv="refresh"></noscript>`, tt.left)
	}
}

func TestBookingUnavailable(t *testing.T) {
	golden.HTML(t, "bookingunavailable", BookingUnavailable("+47 90 91 98 12", "tel:+4790919812").Render())
}

func TestBookingWeekends(t *testing.T) {
	golden.HTML(t, "bookingweekends", BookingWeekends(
		BookingWeekendMonth{Name: "November 2026", Weekends: []BookingWeekend{
			{Dates: "13.–15. november", Status: "Opptatt", Taken: true},
			{Dates: "20.–22. november", Status: "Ledig søndag"},
		}},
		BookingWeekendMonth{Name: "Januar – mars 2027", Note: "Alle helgene er ledige."},
	).Render())
}
