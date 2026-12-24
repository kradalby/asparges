package pages

import (
	"fmt"
	"strings"
	"time"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"

	"github.com/kradalby/asparges/images"
	"github.com/kradalby/asparges/markdown"
	"github.com/kradalby/asparges/seo"
	"github.com/kradalby/asparges/site"
	"github.com/kradalby/asparges/ui"
)

// teaserRunes bounds the gist an event list shows when an event has no
// summary: about three lines beside its photo.
const teaserRunes = 200

// Events is the event list: what is coming, big, each leading
// to its own page, then what has been, quietly. The admin previews a draft
// in it, which may lack a title, a date or a photo.
func Events(s Site, events []site.Event, now time.Time) *elem.Element {
	upcoming, past := site.Split(events, now)

	body := []elem.Node{ui.Container(elem.Div(nil, ui.Headline(Words["/arrangementer"].Heading)))}

	if len(upcoming) > 0 {
		body = append(body, ui.EventRows(eventItems(upcoming)...))
	} else {
		empty := "Ingen kommende arrangementer for øyeblikket."
		if len(past) > 0 {
			empty += " Se tidligere arrangementer nedenfor for et inntrykk av hva som kan komme."
		}

		body = append(body, ui.Container(elem.P(attrs.Props{attrs.Class: "text-center py-12 text-gray-600"}, elem.Text(empty))))
	}

	if len(past) > 0 {
		body = append(body, ui.Container(ui.SectionHeading("Tidligere arrangementer"), ui.EventCards(eventItems(past)...)))
	}

	return s.page(meta("/arrangementer"),
		body...)
}

func eventItems(events []site.Event) []ui.EventItem {
	items := make([]ui.EventItem, len(events))
	for i, e := range events {
		items[i] = ui.EventItem{
			Href:      e.Path(),
			Title:     e.Title,
			DateLabel: e.DateLabel(),
			DateLine:  e.DateLine(),
			Summary:   teaser(e),
			Cancelled: e.Cancelled,
		}

		if !e.Start.IsZero() {
			items[i].Date, items[i].Day = e.Days(), e.Start.String()
		}

		// A draft in the admin's preview may have no photo yet; the list
		// then holds its place.
		if p := e.MainPhoto; p != nil {
			items[i].Photo, items[i].Alt, items[i].By = photoRef(*p, images.Card), altOf(*p), credit(p.Photographer)
		}
	}

	return items
}

// altOf is a photo's description. Of an event's photos only a draft's can lack one (the
// publish rules require it), and the admin's preview must still render it.
func altOf(p site.Photo) string {
	if strings.TrimSpace(p.Alt) == "" {
		return fallbackAlt
	}

	return p.Alt
}

// teaser is the event's gist: its summary, or without one the opening of its
// text.
func teaser(e site.Event) string {
	if e.Summary != "" {
		return e.Summary
	}

	return markdown.Excerpt(e.BodyMD, teaserRunes)
}

func credit(p *site.Photographer) ui.Photographer {
	if p == nil {
		return ui.Photographer{}
	}

	return ui.Photographer{Name: p.Name, Website: p.URL}
}

// Event is an event's own page: banner, the quick facts with the ticket
// button, the poster if it has one, then the whole text and the further
// photos. A past event keeps its page, marked as over, so links and search
// results still land.
func Event(s Site, e site.Event, now time.Time) *elem.Element {
	over := e.IsOver(now)

	kids := []elem.Node{ui.Headline(e.Title)}

	switch {
	case e.Cancelled:
		kids = append(kids, ui.EventNotice(ui.NoticeCancelled))
	case over:
		kids = append(kids, ui.EventNotice(ui.NoticeOver))
	}

	if p := e.MainPhoto; p != nil {
		if ref := photoRef(*p, images.Banner); len(ref.Variants) > 0 {
			kids = append(kids, ui.EventBanner(ref, altOf(*p), credit(p.Photographer)))
		}
	}

	facts := ui.EventFactsProps{DateLabel: e.DateLabel(), DateLine: e.DateLine(), Price: e.PriceText}
	if !over && !e.Cancelled {
		facts.TicketURL = e.TicketURL
	}

	kids = append(kids, ui.EventFacts(facts))

	if e.Summary != "" {
		kids = append(kids, ui.Lead(e.Summary))
	}

	// After the opening words: the poster
	// repeats the facts above it, and the text below goes on from it.
	if p := e.Poster; p != nil {
		if ref := photoRef(*p, images.Full); len(ref.Variants) > 0 {
			kids = append(kids, ui.EventPoster(ref, altOf(*p), credit(p.Photographer)))
		}
	}

	kids = append(kids, markdown.RenderEvent(e.BodyMD)...)

	// The further photos, whole, with the lightbox over them; nothing
	// when there are none.
	kids = append(kids, ui.Gallery(ui.GalleryColumn, galleryPhotos(e.ExtraPhotos)...))

	return s.page(eventMeta(s, e, facts.TicketURL), ui.EventColumn(kids...))
}

// descriptionRunes is about what search results show of a description.
const descriptionRunes = 160

// eventMeta names the event with its days, since a yearly event keeps
// its title, and opens the description with when and where. A cancelled
// event says so first: search results show these, not the page's notice.
func eventMeta(s Site, e site.Event, ticketURL string) ui.Meta {
	m := ui.Meta{Title: e.Title, Path: e.Path()}

	// A preview's form is unchecked: its days could run from year 1, one
	// node each.
	if !s.Preview {
		m.JSONLD = seo.EventNodes(s.BaseURL, seo.EventInput{Event: e, Description: teaser(e), TicketURL: ticketURL})
	}

	description := teaser(e)

	// Only a draft in the admin's preview has no date yet.
	if !e.Start.IsZero() {
		day := e.Days()
		m.Title += " – " + day
		when := fmt.Sprintf("%s på %s i %s, %s", day, seo.Venue.Name, seo.Venue.Area, seo.Venue.Municipality)
		description = strings.TrimSuffix(when+": "+description, ": ")
	}

	if e.Cancelled {
		m.Title = "Avlyst: " + m.Title
		description = strings.TrimSpace("Avlyst. " + description)
	}

	m.Description = seo.Clip(description, descriptionRunes)

	m.Image, _ = seo.EventImage(e)

	return m
}
