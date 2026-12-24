package ui

import (
	"slices"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"

	"github.com/kradalby/asparges/images"
)

// EventItem is an event as the event lists show it: enough to tempt a
// reader into the event's own page.
type EventItem struct {
	Href  string
	Title string
	// DateLabel and DateLine are the event's "Dato:" sentence; Date is the
	// short form for the quiet past list, and Day the same as YYYY-MM-DD
	// for machines (<time datetime>).
	DateLabel string
	DateLine  string
	Date      string
	Day       string
	Summary   string
	Cancelled bool
	Photo     images.Ref
	Alt       string
	By        Photographer
}

// EventRows is the list of coming events: big photo rows,
// each with the title, when, the gist and a way in.
func EventRows(items ...EventItem) elem.Node {
	rows := make([]Row, len(items))
	for i, it := range items {
		rows[i] = Row{Photo: it.Photo, Alt: it.Alt, By: it.By, Href: it.Href, Body: eventTeaser(it)}
	}

	return PhotoRows(RowEvent, rows...)
}

func eventTeaser(it EventItem) []elem.Node {
	body := []elem.Node{}
	if it.Cancelled {
		body = append(body, cancelledBadge())
	}

	body = append(body,
		elem.H2(attrs.Props{attrs.Class: headlineClass + " hyphens-auto"},
			elem.A(attrs.Props{attrs.Href: it.Href, attrs.Class: "hover:text-rust"}, elem.Text(it.Title))),
		EventDetail(it.DateLabel, it.DateLine),
	)

	if it.Summary != "" {
		body = append(body, elem.P(attrs.Props{attrs.Class: "pb-3 text-lg text-sort"}, elem.Text(it.Summary)))
	}

	return append(body, ButtonLink(ButtonLinkProps{Href: it.Href, Label: "Les mer", AriaLabel: "Les mer om " + it.Title}))
}

func cancelledBadge() elem.Node {
	return elem.P(attrs.Props{attrs.Class: "inline-block px-2 py-1 bg-rust text-white text-xs font-bold uppercase tracking-wide"}, elem.Text("Avlyst"))
}

// EventCards is the quiet list of past events: a grid of small photos with
// title and date, each leading to the event's page.
func EventCards(items ...EventItem) elem.Node {
	cards := make([]elem.Node, len(items))
	for i, it := range items {
		pic := pictureOrPlaceholder(PictureProps{
			Photo: it.Photo, Alt: it.Alt, Layout: LayoutCardGrid,
			Class: "w-full aspect-4/5 object-cover",
		})

		kids := []elem.Node{
			// At text-xl the title is normal-size text, which needs 4.5:1:
			// rust has 5.7 on white, the headings' tre only 3.5.
			elem.H3(attrs.Props{attrs.Class: "pt-2 font-display text-xl text-rust break-words hyphens-auto"},
				elem.A(attrs.Props{attrs.Href: it.Href, attrs.Class: "hover:text-sort"}, elem.Text(it.Title))),
			elem.P(attrs.Props{attrs.Class: "text-sm text-brown-text"}, cardDate(it)),
		}
		if it.Cancelled {
			kids = append(kids, cancelledBadge())
		}

		// Drawn first but last in the markup, so Tab reaches the title
		// before the photo's credit.
		kids = append(kids, elem.Div(attrs.Props{attrs.Class: "order-first w-full"}, PhotoCredit(it.By, hiddenLink(it.Href, pic))))

		// The cap keeps a card photo within images.Card's SharpWidth.
		cards[i] = elem.Li(attrs.Props{attrs.Class: "flex flex-col items-start max-w-192"}, kids...)
	}

	return elem.Ul(attrs.Props{attrs.Class: "grid grid-cols-2 gap-4 px-4 pb-8 md:grid-cols-3 md:gap-6 md:px-0 lg:grid-cols-4"}, cards...)
}

// cardDate is the day as written, with its machine-readable form when known.
func cardDate(it EventItem) elem.Node {
	if it.Day == "" {
		return elem.Text(it.Date)
	}

	return elem.Time(attrs.Props{attrs.Datetime: it.Day}, elem.Text(it.Date))
}

// EventBanner is the wide photo at the top of an event page, the page's
// main image, with its credit.
func EventBanner(photo images.Ref, alt string, by Photographer) elem.Node {
	return elem.Div(attrs.Props{attrs.Class: "my-4"},
		shownCredit(by, Picture(PictureProps{
			Photo: photo, Alt: alt, Layout: LayoutBanner, Priority: Hero,
			Class: "w-full h-auto aspect-video object-cover",
		})))
}

// EventPoster is an event's poster in its text: whole, at most the column's
// width and never wider than its own pixels, so its words stay sharp. It
// links to the largest file, which a phone can zoom into.
func EventPoster(photo images.Ref, alt string, by Photographer) elem.Node {
	_, img := encodings(photo)
	largest := slices.MaxFunc(img.variants, func(a, b images.Variant) int { return a.Width - b.Width })

	return elem.Div(attrs.Props{attrs.Class: "my-8"},
		shownCredit(by, elem.A(attrs.Props{attrs.Href: largest.URL, attrs.Class: "block"},
			Picture(PictureProps{
				Photo: photo, Alt: alt, Layout: LayoutBanner,
				Class: "block mx-auto h-auto max-w-full",
			}))))
}

// EventColumn is an event page's reading column: a comfortable line length
// centred on wide screens, inset on a phone.
func EventColumn(kids ...elem.Node) elem.Node {
	return Container(elem.Article(attrs.Props{attrs.Class: "max-w-4xl mx-auto w-full pb-8 px-4 text-sort md:px-0"}, kids...))
}

// Notice is a state of an event a visitor must not miss.
type Notice int

// The notices. The zero value is invalid.
const (
	_ Notice = iota
	// NoticeOver marks a past event; its page stays for the record.
	NoticeOver
	// NoticeCancelled marks an event that will not take place.
	NoticeCancelled
)

// EventNotice is a band at the top of an event page saying it is over or
// cancelled. Over points on to what is coming.
func EventNotice(n Notice) elem.Node {
	switch n {
	case NoticeOver:
		return elem.P(attrs.Props{attrs.Class: "my-4 p-4 bg-brown/20 text-sort"},
			elem.Strong(attrs.Props{attrs.Class: "font-bold"}, elem.Text("Arrangementet er over.")),
			elem.Text(" "),
			elem.A(attrs.Props{attrs.Href: "/arrangementer", attrs.Class: "underline"}, elem.Text("Se kommende arrangementer")))
	case NoticeCancelled:
		return elem.P(attrs.Props{attrs.Class: "my-4 p-4 bg-rust text-white font-bold"}, elem.Text("Arrangementet er avlyst."))
	}

	panic("ui: EventNotice needs a Notice")
}

// EventFactsProps configures EventFacts. Empty fields are left out.
type EventFactsProps struct {
	DateLabel, DateLine string
	Price               string
	// TicketURL leads to the ticket shop; pages leave it empty once the
	// event is over or cancelled.
	TicketURL string
}

// EventFacts is the quick information at the top of an event page: when,
// what it costs, and the ticket button.
func EventFacts(p EventFactsProps) elem.Node {
	kids := []elem.Node{EventDetail(p.DateLabel, p.DateLine)}

	if p.Price != "" {
		kids = append(kids, EventDetail("Pris:", p.Price))
	}

	if p.TicketURL != "" {
		kids = append(kids, ButtonLink(ButtonLinkProps{Href: p.TicketURL, Label: "Billetter", External: true}))
	}

	return elem.Div(attrs.Props{attrs.Class: "bg-brown/20 px-6 pt-6 pb-4 my-6"}, kids...)
}

// EventDetail is one fact about an event, its label in bold: "Dato: …".
// label carries its own colon, as site.Event.DateLabel does.
func EventDetail(label, value string) elem.Node {
	return elem.P(attrs.Props{attrs.Class: "pb-3 text-sort"},
		elem.Strong(attrs.Props{attrs.Class: "font-bold"}, elem.Text(label)),
		elem.Text(" "+value))
}
