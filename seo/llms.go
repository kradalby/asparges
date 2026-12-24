package seo

import (
	"fmt"
	"slices"
	"strings"
	"time"

	kraseo "github.com/kradalby/kra/seo"

	"github.com/kradalby/asparges/booking"
	"github.com/kradalby/asparges/site"
)

// Pages is every indexable page, grouped as llms.txt lists them; the
// sitemap lists All. One list for both, so neither can miss a page.
type Pages struct {
	// Site is the pages that are not an event's.
	Site []kraseo.Page
	// Upcoming and Past are the published events, in site.Split's order.
	Upcoming, Past []kraseo.Page
}

// All is every page: what sitemap.xml and IndexNow list.
func (p Pages) All() []kraseo.Page {
	return slices.Concat(p.Site, p.Upcoming, p.Past)
}

// EventPage is e's page, noted with when it is.
func EventPage(e site.Event, lastMod time.Time) kraseo.Page {
	note := strings.TrimSuffix(e.DateLine(), " på "+Venue.Name)
	if e.Cancelled {
		note += " (avlyst)"
	}

	return kraseo.Page{Path: e.Path(), Title: e.Title, Note: note, LastMod: lastMod}
}

// LLMs is /llms.txt (llmstxt.org): the venue in a few lines of Markdown for
// AI assistants, made from Venue, every indexable page and, if the server
// reads it, the booking calendar.
func LLMs(baseURL string, p Pages, cal booking.Calendar) string {
	v := Venue
	s := kraseo.Site{
		Name:    v.Name,
		Summary: v.Description,
		Facts: []string{
			fmt.Sprintf("Adresse: %s (%s kommune, %s)", v.AddressLine(), v.Municipality, v.Region),
			"Telefon: " + v.Phone,
			"Nettside: " + baseURL + "/",
			"Facebook: " + v.Facebook,
			"Instagram: " + v.Instagram,
		},
	}

	rooms := kraseo.Section{Title: "Lokaler"}
	for _, r := range v.Rooms {
		rooms.Items = append(rooms.Items, kraseo.Item{Text: fmt.Sprintf("%s: plass til %d gjester", r.Name, r.Guests)})
	}

	s.Sections = []kraseo.Section{
		rooms,
		{Title: "Sider", Items: items(p.Site)},
		{Title: "Kommende arrangementer", Items: items(p.Upcoming)},
	}
	if len(p.Upcoming) == 0 {
		s.Sections[2].Intro = "Ingen kommende arrangementer for øyeblikket."
	}

	if len(p.Past) > 0 {
		s.Sections = append(s.Sections, kraseo.Section{Title: "Tidligere arrangementer", Items: items(p.Past)})
	}

	if cal.On() {
		s.Sections = append(s.Sections, freeWeekends(cal))
	}

	return kraseo.LLMs(baseURL, s)
}

// items are pages as list lines. Event titles are typed in the admin, and
// kraseo.LLMs writes text as given: a line break would end the line, and a
// bracket or backslash the link.
func items(pages []kraseo.Page) []kraseo.Item {
	out := kraseo.PageItems(pages)
	for i, it := range out {
		out[i].Text = linkText.Replace(oneLine(it.Text))
		out[i].Note = oneLine(it.Note)
	}

	return out
}

var linkText = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`)

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// freeWeekends is the coming year's free weekends by month: what someone
// planning a wedding asks first. Past weekends are no use to anyone, and
// past a year the list would mostly be days nobody has asked for yet. It
// says when it was read: crawlers keep the file for weeks.
func freeWeekends(cal booking.Calendar) kraseo.Section {
	read := cal.Read.In(site.Oslo)
	sec := kraseo.Section{
		Title: "Ledige helger",
		Intro: fmt.Sprintf("Fra bookingkalenderen slik den var %s kl. %s, for %s. En helg er fredag til søndag. "+
			"En ledig helg kan være booket siden: ring %s for å bekrefte en dato.",
			site.NorwegianDate(site.DateOf(read)), read.Format("15.04"),
			strings.ToLower(booking.MonthRange(cal.First(), cal.First().MonthStart(booking.MinMonths-1))), Venue.Phone),
	}

	for _, m := range cal.WeekendsAhead(booking.MinMonths) {
		var free []string

		for _, w := range m.Weekends {
			switch status := w.Status(); {
			case w.AllFree():
				free = append(free, w.Dates())
			case status != "Opptatt":
				free = append(free, w.Dates()+" ("+strings.TrimPrefix(status, "Ledig ")+")")
			}
		}

		list := strings.Join(free, ", ")

		switch {
		case m.Folded():
			list = "alle helgene"
		case len(free) == 0:
			list = "ingen"
		}

		sec.Items = append(sec.Items, kraseo.Item{Text: m.Name() + ": " + list})
	}

	return sec
}
