// Package pages builds the public pages of aspargesgaarden.no from the ui
// kit. HTML is only ever produced through elem-go, never a template
// language, so every value is escaped by construction.
//
// The words of the site's own pages are Markdown files in content/; an
// event's come from the database.
package pages

import (
	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"

	"github.com/kradalby/asparges/booking"
	"github.com/kradalby/asparges/content"
	"github.com/kradalby/asparges/images"
	"github.com/kradalby/asparges/markdown"
	"github.com/kradalby/asparges/seo"
	"github.com/kradalby/asparges/site"
	"github.com/kradalby/asparges/static"
	"github.com/kradalby/asparges/ui"
)

// Site is what every page needs from the running service.
type Site struct {
	// BaseURL is the public origin, without a trailing slash.
	BaseURL string
	// Menu is the main menu; build it with Menu.
	Menu []ui.MenuItem
	// Umami is the analytics site; the zero value loads no tracker.
	Umami ui.Umami
	// NoIndex is the beta site (--noindex); see seo.Meta.
	NoIndex bool
	// Calendar is the contact page's booking calendar; the zero value
	// shows none.
	Calendar booking.Calendar
	// Preview is the admin's preview of a form, which drops every script:
	// an event page then builds no structured data for it to drop.
	Preview bool
}

// photoRef is what ui.Picture needs to show an uploaded photo as kind. It
// is never the whole photo in place of a crop: a photo with no variants of
// kind (a line of pixels, a crop outside the photo) gets the zero Ref.
func photoRef(p site.Photo, kind images.Kind) images.Ref {
	ref, _ := images.RefFor(p.Image(), kind)
	return ref
}

func (s Site) page(meta ui.Meta, body ...elem.Node) *elem.Element {
	meta.NoIndex = s.NoIndex

	return ui.Page(ui.PageProps{BaseURL: s.BaseURL, Meta: meta, Menu: s.Menu, Umami: s.Umami}, body...)
}

// Words are the site's own pages' files in content/, by address. A title
// is also the page's name in llms.txt; menu labels are shorter.
var Words = map[string]content.File{
	"/":              content.MustRead("forside.md"),
	"/lokaler":       content.MustRead("lokaler.md"),
	"/arrangementer": content.MustRead("arrangementer.md"),
	"/galleri":       content.MustRead("galleri.md"),
	"/om-oss":        content.MustRead("om-oss.md"),
	"/kontakt":       content.MustRead("kontakt.md"),
}

var (
	rooms    = content.MustReadDir("lokaler")
	notFound = content.MustRead("ikke-funnet.md")
)

// meta is the head of the page at path, in its Words.
func meta(path string) ui.Meta {
	return ui.Meta{Title: Words[path].Title, Description: Words[path].Description, Path: path}
}

// Menu is the main menu. events are the entries of events marked "Vis i
// menyen" (site.Menu); they follow Arrangementer.
func Menu(events ...site.MenuEntry) []ui.MenuItem {
	items := []ui.MenuItem{
		{Label: "Lokaler", Href: "/lokaler"},
		{Label: "Arrangementer", Href: "/arrangementer"},
	}
	for _, e := range events {
		items = append(items, ui.MenuItem{Label: e.Label, Href: e.Path})
	}

	return append(items,
		ui.MenuItem{Label: "Galleri", Href: "/galleri"},
		ui.MenuItem{Label: "Om gården", Href: "/om-oss"},
		ui.MenuItem{Label: "Kontakt", Href: "/kontakt"},
	)
}

// Fixed are the pages that show nothing from the database, by address.
// The server routes them from here, and each page's canonical path is its
// key.
var Fixed = map[string]func(Site) *elem.Element{
	"/":        Front,
	"/lokaler": Lokaler,
	"/om-oss":  OmOss,
	"/kontakt": Kontakt,
}

// Front is the front page: the farm photo, filling the screen.
func Front(s Site) *elem.Element {
	m := meta("/")
	m.JSONLD = []any{seo.VenueNode(s.BaseURL), seo.WebSiteNode(s.BaseURL)}

	return s.page(m,
		ui.Backdrop(Words["/"].Heading, static.Photo("forside")),
	)
}

// Lokaler presents the rooms and what comes with them.
func Lokaler(s Site) *elem.Element {
	rows := make([]ui.Row, len(rooms))
	for i, r := range rooms {
		rows[i] = ui.Row{
			Photo: static.Photo(r.Photo), Alt: r.Alt, By: ui.Photographer{Name: r.Credit, Website: r.CreditURL},
			Body: markdown.Render(r.Text),
		}
	}

	return s.page(meta("/lokaler"),
		ui.Container(elem.Div(nil, ui.Headline(Words["/lokaler"].Heading))),
		ui.PhotoRows(ui.RowFacility, rows...),
	)
}

// The kinds of gatherings the farm hosts, shown as pictograms.
var occasions = []struct {
	icon ui.Icon
	name string
}{
	{ui.IconBryllup, "Bryllup"},
	{ui.IconMinnestund, "Minnestund"},
	{ui.IconDaap, "Dåp"},
	{ui.IconJulebord, "Julebord"},
	{ui.IconBursdag, "Bursdag"},
	{ui.IconKonferanse, "Konferanse"},
	{ui.IconFeiring, "Feiring"},
	{ui.IconNyttaar, "Nyttår"},
	{ui.IconVitnemaal, "Vitnemål"},
	{ui.IconKonfirmasjon, "Konfirmasjon"},
}

// OmOss is about the farm and its hosts.
func OmOss(s Site) *elem.Element {
	icons := make([]elem.Node, len(occasions))
	for i, o := range occasions {
		icons[i] = elem.Div(attrs.Props{attrs.Class: "w-1/3 p-2"}, ui.IconImage(o.icon, o.name))
	}

	return s.page(meta("/om-oss"),
		ui.Container(
			elem.Div(nil, ui.Headline(Words["/om-oss"].Heading)),
			elem.Div(attrs.Props{attrs.Class: "flex flex-row flex-wrap"},
				elem.Div(attrs.Props{attrs.Class: "w-full px-5 text-sort md:w-1/2 md:px-0"},
					append(markdown.Render(Words["/om-oss"].Text), ui.ContactLink())...),
				elem.Div(attrs.Props{attrs.Class: "w-full flex flex-row flex-wrap content-start justify-center md:w-1/2 md:-mt-12"}, icons...),
			),
		),
	)
}

// Galleri is the photo gallery, photos in the admin's order.
func Galleri(s Site, photos []site.Photo) *elem.Element {
	m := meta("/galleri")

	// The first photo is the one the owner put first: the link preview.
	if len(photos) > 0 {
		m.Image, _ = seo.PhotoImage(photos[0])
	}

	return s.page(m,
		ui.Container(
			elem.Div(nil, ui.Headline(Words["/galleri"].Heading)),
			ui.Gallery(ui.GalleryPage, galleryPhotos(photos)...),
		),
	)
}

// fallbackAlt names a photo stored without alt text, so its link still says
// where it leads. The admin requires alt text only on photos a published
// event shows; gallery photos may lack it.
const fallbackAlt = "Bilde fra Aspargesgården"

// galleryPhotos is what ui.Gallery shows of stored photos, in their order:
// the whole photo, its alt text and its photographer. A photo with no
// whole size is left out, not the page with it.
func galleryPhotos(photos []site.Photo) []ui.GalleryPhoto {
	out := make([]ui.GalleryPhoto, 0, len(photos))

	for _, p := range photos {
		g := ui.GalleryPhoto{Photo: photoRef(p, images.Full), Alt: altOf(p), Caption: p.Caption, By: credit(p.Photographer)}
		if len(g.Photo.Variants) > 0 {
			out = append(out, g)
		}
	}

	return out
}

// NotFound answers every address the site does not have. It has no
// canonical address of its own.
func NotFound(s Site) *elem.Element {
	return s.page(ui.Meta{Title: notFound.Title, Description: notFound.Description},
		ui.Container(
			elem.Div(nil, ui.Headline(notFound.Heading)),
			elem.Div(attrs.Props{attrs.Class: "px-5 md:px-0"}, markdown.Render(notFound.Text)...),
		),
	)
}
