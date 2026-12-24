// Package ui is the component kit of aspargesgaarden.no: elem-go components
// in the site's own look. Pages compose these instead of writing markup, and
// every photo goes through Picture.
//
// Conventions:
//
//   - Class strings are Tailwind v4 utilities, written whole in the Go
//     source so the Tailwind scanner finds them (static/input.css @source).
//     Never build a class name from parts.
//   - One utility per CSS property per variant on an element: v4 orders
//     utilities itself, so a second one is not "the later one wins".
//   - Enum-like props (Layout, Priority, RowKind, Icon) are typed constants
//     whose zero value panics or is the safe choice; tests render every page,
//     so a mistake fails there and not in front of a visitor.
//   - Only origins in external.go may be loaded from; CSP enforces it.
package ui

import (
	"slices"
	"strings"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
	kraseo "github.com/kradalby/kra/seo"

	"github.com/kradalby/asparges/seo"
	"github.com/kradalby/asparges/static"
)

// Meta is what a page says about itself; kra/seo writes its tags. Page fills
// in the site name, the locale and, without a photo, the default preview.
type Meta = kraseo.Meta

// PageProps configures a Page.
type PageProps struct {
	// BaseURL is the public origin, without a trailing slash.
	BaseURL string
	Meta    Meta
	// Menu is the main menu, in order.
	Menu []MenuItem
	// Umami is the analytics site; the zero value loads no tracker.
	Umami Umami
}

// Page is a whole HTML document: head, header, the body nodes, footer and
// analytics. Every public page goes through it.
func Page(p PageProps, body ...elem.Node) *elem.Element {
	m := p.Meta
	m.SiteName, m.Locale = seo.Venue.Name, seo.Locale

	if m.Image.URL == "" {
		m.Image = seo.DefaultImage()
	}

	tags, err := kraseo.Tags(p.BaseURL, m)
	if err != nil {
		// Only JSON-LD fails, and its nodes are seo's own types.
		panic("ui: page head: " + err.Error())
	}

	head := append([]elem.Node{
		elem.Meta(attrs.Props{attrs.Charset: "utf-8"}),
		elem.Meta(attrs.Props{attrs.Name: "viewport", attrs.Content: "width=device-width, initial-scale=1"}),
	}, tags...)

	// The .ico is for browsers without SVG icons; sizes="any" on it would
	// make Chrome prefer it to the SVG.
	head = append(head,
		elem.Link(attrs.Props{attrs.Rel: "icon", attrs.Href: static.Assets.URL("favicon.ico"), attrs.Sizes: "32x32"}),
		elem.Link(attrs.Props{attrs.Rel: "icon", attrs.Href: static.Assets.URL("favicon.svg"), attrs.Type: "image/svg+xml"}),
	)

	// The stylesheet would ask for the fonts only once it has been parsed.
	// The display font sets only headings (font-display), which some pages
	// (the front) have none of, and an unused preload competes with the
	// page's photo.
	display := holds(body, func(e *elem.Element) bool {
		return slices.Contains(strings.Fields(e.Attrs[attrs.Class]), "font-display")
	})
	for _, u := range static.Assets.FontURLs("site.css") {
		if strings.Contains(u, "Cardillac") && !display {
			continue
		}

		head = append(head, elem.Link(attrs.Props{
			attrs.Rel:         "preload",
			attrs.Href:        u,
			"as":              "font",
			attrs.Type:        "font/woff2",
			attrs.Crossorigin: "anonymous",
		}))
	}

	head = append(head, elem.Link(attrs.Props{attrs.Rel: "stylesheet", attrs.Href: static.Assets.URL("site.css")}))

	if u := p.Umami; u.On() {
		head = append(head, elem.Script(attrs.Props{
			attrs.Src: umamiScript, "data-website-id": u.SiteID, "data-domains": u.Domain, attrs.Defer: "true",
		}))
	}

	// The site's own scripts load only where their markup is, so a page
	// author cannot forget or misplace one.
	if holdsGallery(body) {
		head = append(head, elem.Script(attrs.Props{attrs.Src: static.Assets.URL("gallery.js"), attrs.Defer: "true"}))
	}

	if cal, ok := calendarIn(body); ok {
		head = append(head,
			elem.Script(attrs.Props{attrs.Src: static.Assets.URL("calendar.js"), attrs.Defer: "true"}),
			calendarRefresh(cal))
	}

	kids := append([]elem.Node{Header(p.Menu, p.Meta.Path)},
		// display: contents keeps the body's flex column whole while
		// still marking the main landmark.
		elem.Main(attrs.Props{attrs.Class: "contents"}, body...),
		Footer())

	return elem.Html(attrs.Props{attrs.Lang: "nb"},
		elem.Head(nil, head...),
		elem.Body(nil, elem.Div(attrs.Props{attrs.Class: "antialiased flex flex-col h-screen justify-start"}, kids...)),
	)
}

// MenuItem is one entry of the main menu.
type MenuItem struct {
	Label string
	Href  string
}

// Header is the logo and the main menu. Below lg (a phone, or a desktop
// zoomed in) the menu folds into a <details>: its <summary> is the burger,
// which a keyboard reaches and which tells a screen reader whether the menu
// is open, without JavaScript. The burger sits in the logo's row and the
// menu opens below it. From lg the menu is a plain
// row; display: none hides the copy for the other width, so a screen reader
// only ever meets one.
// One item is marked as the current page and keeps its colour on hover: the
// one linking to current itself, else the section current lies in. An event
// in the menu lives under /arrangementer, so only its own page marks it.
func Header(menu []MenuItem, current string) elem.Node {
	marked := slices.IndexFunc(menu, func(m MenuItem) bool { return m.Href == current })
	if marked < 0 {
		marked = slices.IndexFunc(menu, func(m MenuItem) bool { return m.Href == "/"+firstSegment(current) })
	}

	items := make([]elem.Node, len(menu))
	for i, m := range menu {
		items[i] = headerLink(m, i == marked)
	}

	nav := func(p attrs.Props) elem.Node {
		p[attrs.AriaLabel] = "Hovedmeny"

		return elem.Nav(p, elem.Ul(attrs.Props{attrs.Class: "items-center justify-between text-base text-brown-link lg:flex"}, items...))
	}

	return elem.Header(attrs.Props{attrs.Class: "relative flex flex-wrap items-center px-4 py-0 border-b border-brown-border lg:px-16 lg:py-2"},
		// Below lg the burger is out of flow: mr-5 keeps its 20 px free, and
		// the logo's own width as basis keeps the menu's row from squeezing
		// in beside the logo at zero width.
		elem.Div(attrs.Props{attrs.Class: "flex flex-auto mr-5 justify-between items-center lg:flex-1 lg:mr-0"},
			elem.A(attrs.Props{attrs.Href: "/"},
				elem.Img(attrs.Props{
					// Squeezed between 1024 and 1280 px, it shrinks whole.
					attrs.Class: "h-28 object-contain object-left",
					attrs.Src:   static.Assets.URL("Aspargesgaarden_HOVEDLOGO_bredde_DempetSort.png"),
					attrs.Alt:   "Aspargesgården",
				}))),
		// Closed, the details holds only the summary, which is out of flow,
		// so its row has no height; open, the menu fills that row. 38 px
		// down centres the 36 px summary beside the 112 px logo; its padding
		// keeps the burger where it was and frames it for the focus ring.
		elem.Details(attrs.Props{attrs.Class: "w-full lg:hidden"},
			elem.Summary(attrs.Props{attrs.Class: "absolute top-[38px] right-2 p-2 cursor-pointer list-none [&::-webkit-details-marker]:hidden"},
				elem.Raw(burger), elem.Span(attrs.Props{attrs.Class: "sr-only"}, elem.Text("Meny"))),
			nav(attrs.Props{})),
		nav(attrs.Props{attrs.Class: "hidden lg:flex lg:items-center"}),
	)
}

// elem-go has no SVG elements; the classes inside are still scanned.
const burger = `<svg class="block fill-current text-brown-link" width="20" height="20" viewBox="0 0 20 20" aria-hidden="true"><path d="M0 3h20v2H0V3zm0 6h20v2H0V9zm0 6h20v2H0v-2z"></path></svg>`

func headerLink(m MenuItem, current bool) elem.Node {
	link := attrs.Props{
		attrs.Href: m.Href,
		attrs.Class: cls("font-bold text-sm text-sort uppercase",
			onClass(current, "hover:text-brown-text"),
			onClass(!current, "hover:text-mork-eukalyptus")),
	}
	if current {
		link["aria-current"] = "page"
	}

	return elem.Li(attrs.Props{attrs.Class: "block py-3 px-0 lg:p-4 lg:px-6"}, elem.A(link, elem.Text(m.Label)))
}

func firstSegment(path string) string {
	seg, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")

	return seg
}

// Footer links to the farm's social media.
func Footer() elem.Node {
	return elem.Footer(attrs.Props{attrs.Class: "w-full text-center p-4"},
		elem.Div(nil,
			ContactPoint(seo.Venue.Facebook, "fb.png", "Facebook"),
			ContactPoint(seo.Venue.Instagram, "insta.png", "Instagram"),
		))
}

// ContactPoint is a social media icon that grows on hover and opens the
// profile in a new tab. icon names an embedded file.
func ContactPoint(href, icon, name string) elem.Node {
	return elem.A(attrs.Props{
		attrs.Class:  "inline-block w-14 h-14 p-2 transition duration-200 ease-in-out hover:scale-125",
		attrs.Href:   href,
		attrs.Target: "_blank",
		attrs.Rel:    "noopener noreferrer",
	}, elem.Img(attrs.Props{attrs.Src: static.Assets.URL(icon), attrs.Alt: name}))
}
