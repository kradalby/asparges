package main

import (
	"io"
	"slices"
	"strings"
	"time"

	"github.com/kradalby/kra/promrules"
)

// missing is a scrape that works but lacks one of metrics. Each is checked
// by itself: an alert on a metric that is gone is quiet, whatever the others
// say.
func missing(metrics ...string) string {
	absent := make([]string, len(metrics))
	for i, m := range metrics {
		absent[i] = `absent(` + m + `)`
	}

	return `max by (job) (` + strings.Join(absent, ` or `) + `) and on() ` + scrapeUp + ` == 1`
}

var imageRules = []promrules.Rule{
	{
		Alert:  "AspargesPhotosFailed",
		Expr:   failedPhotos + ` > 0`,
		Labels: promrules.Severity("warning"),
		Annotations: promrules.About("asparges could not prepare {{ $value }} photos",
			"Pages show those pictures as missing until a retry succeeds. The admin marks them; "+
				"journalctl -u asparges says why."),
	},
	{
		Alert: "AspargesImageQueueStuck",
		// A full rebuild keeps the queue up for longer than an hour while it
		// builds, so only waiting with nothing built is stuck.
		Expr:   queueLength + ` > 0 unless on() increase(` + variantsBuilt + hour + `) > 0`,
		For:    "15m",
		Labels: promrules.Severity("warning"),
		Annotations: promrules.About("asparges image queue is stuck at {{ $value }}",
			"Photos wait for their sizes but none were built in the last hour. See journalctl -u asparges."),
	},
	{
		Alert:  "AspargesMetricsMissing",
		Expr:   missing(queueLength, variantsBuilt, failedPhotos),
		For:    "15m",
		Labels: promrules.Severity("warning"),
		Annotations: promrules.About("asparges is up but an image metric its alerts need is absent",
			"One of the asparges_images_ metrics is gone (a rename?); the image alerts that use it are blind until fixed."),
	},
}

// The calendar's gauges exist only where calendarURL is set, so these rules
// are added only for such a host.
var calendarRules = []promrules.Rule{
	{
		Alert: "AspargesCalendarHidden",
		// Also never read since start. The for rides out a restart's first read.
		Expr:   calendarShown + ` == 0`,
		For:    "5m",
		Labels: promrules.Severity("critical"),
		Annotations: promrules.About("aspargesgaarden.no is not showing the booking calendar",
			`Visitors to /kontakt see "Kalenderen er ikke tilgjengelig" and a phone number instead of the calendar: `+
				"no good read of the Google feed for 30 minutes, or none since start. "+
				"journalctl -u asparges names the fetch error or the refused event."),
	},
	{
		Alert: "AspargesCalendarStale",
		// Three 5-minute reads in a row failed; never read is Hidden's case.
		Expr:   calendarAge + ` > 900`,
		For:    "2m",
		Labels: promrules.Severity("warning"),
		Annotations: promrules.About("asparges has not read the booking calendar for 15 minutes",
			"The calendar is still shown from the last good read; it is hidden at 30 minutes. "+
				"journalctl -u asparges says why the reads fail."),
	},
	{
		Alert: "AspargesCalendarRefused",
		// Refused content, not just Google down.
		Expr:   promrules.Rose(calendarRefused, 15*time.Minute),
		Labels: promrules.Severity("warning"),
		Annotations: promrules.About("asparges refused the booking calendar's content",
			"Google answered, but the calendar holds something the site will not guess at, most likely an event "+
				"just made or changed in Google Calendar (an unusual repeat, a time zone, a date that ends before it starts). "+
				"journalctl -u asparges names the event; change it in Google Calendar and the next read, within 5 minutes, "+
				"takes it. Until then the last good read is shown, and it is hidden after 30 minutes."),
	},
	{
		Alert: "AspargesCalendarDatesDropped",
		// Half gone within a day is cancellations or a fault. Reads count what
		// they took away, down to a calendar's last booking, but not across an
		// outage longer than the kept copy lives. The day's highest sees that,
		// and there the clock alone takes at most two days (Oslo's spring
		// midnights are 23 hours apart). Only while shown: hidden already pages.
		Expr: `(` + takenAhead + ` < ` + takenLost +
			` or ` + takenAhead + ` < 0.5 * max_over_time(` + takenAhead + `[1d])` +
			` and max_over_time(` + takenAhead + `[1d]) - ` + takenAhead + ` > 2)` +
			` and ` + calendarShown + ` == 1`,
		For:    "15m",
		Labels: promrules.Severity("warning"),
		Annotations: promrules.About("The booking calendar lost half its taken days within a day",
			"asparges shows {{ $value }} taken days from today on, and lost more than that within a day. "+
				"If no one cancelled that many bookings, check the calendar's events and sharing in Google Calendar."),
	},
	{
		Alert: "AspargesCalendarMetricsMissing",
		// Critical: without them a wrong calendar, or none, pages nobody.
		Expr:   missing(calendarShown, calendarRead, calendarRefused, takenAhead, takenLostTotal),
		For:    "15m",
		Labels: promrules.Severity("critical"),
		Annotations: promrules.About("asparges is up but a calendar metric its alerts need is absent",
			"One of the asparges_calendar_ metrics is gone (a rename, or the calendar no longer configured); "+
				"the calendar alerts that use it are blind until fixed."),
	},
}

// alertRules binds the rules to one host's scrape job. Every selector names
// the job: unscoped, another host's series would answer for this one.
func alertRules(scrapeJob string, calendar bool) promrules.Group {
	rules := imageRules
	if calendar {
		rules = slices.Concat(imageRules, calendarRules)
	}

	return promrules.Bind("asparges", scrapeJob, rules)
}

func runAlerts(w io.Writer, scrapeJob string, calendar bool) error {
	return promrules.Write(w, alertRules(scrapeJob, calendar))
}
