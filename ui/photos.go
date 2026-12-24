package ui

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"

	"github.com/kradalby/asparges/images"
)

// Layout is where a picture sits on the page. It decides the sizes hint, so
// the browser fetches the smallest variant that is still sharp.
type Layout int

// The layouts. The zero value is invalid so a forgotten Layout panics in
// tests instead of guessing a size.
const (
	_ Layout = iota
	// LayoutFullscreen covers the viewport (the front page backdrop).
	LayoutFullscreen
	// LayoutRowPhoto is the photo column of PhotoRows: full width on a
	// phone, half from md, a third from lg, at most 48rem.
	LayoutRowPhoto
	// LayoutBanner is a photo as wide as EventColumn: the banner at the top
	// of an event page, and its poster.
	LayoutBanner
	// LayoutCardGrid is a photo in EventCards: half the width on a phone,
	// a third from md, a quarter from lg, at most 48rem.
	LayoutCardGrid
	// LayoutHalfColumn is a photo in a two-column grid inside EventColumn.
	LayoutHalfColumn
	// LayoutGallery is a Gallery thumbnail: full width on a phone, 20rem
	// from md, 27rem from lg.
	LayoutGallery
)

func (l Layout) sizes(photo images.Ref) string {
	switch l {
	case LayoutFullscreen:
		// object-cover on a portrait screen is as wide as the screen is tall
		// times the photo's aspect, far wider than 100vw on a phone.
		if photo.Height == 0 {
			return "100vw"
		}

		return "max(100vw, " + strconv.Itoa((100*photo.Width+photo.Height-1)/photo.Height) + "vh)"
	case LayoutRowPhoto:
		return "(min-width: 144rem) 48rem, (min-width: 64rem) 33vw, (min-width: 48rem) 50vw, 100vw"
	case LayoutBanner:
		return "(min-width: 56rem) 56rem, 100vw"
	case LayoutCardGrid:
		return "(min-width: 192rem) 48rem, (min-width: 64rem) 25vw, (min-width: 48rem) 33vw, 50vw"
	case LayoutHalfColumn:
		return "(min-width: 56rem) 28rem, 50vw"
	case LayoutGallery:
		return "(min-width: 64rem) 27rem, (min-width: 48rem) 20rem, 100vw"
	}

	panic("ui: Picture needs a Layout")
}

// Priority says whether a picture is the page's main image.
type Priority int

// The priorities. Lazy is the zero value: a picture is only fetched early
// when a caller says so.
const (
	// Lazy loads when the picture nears the viewport.
	Lazy Priority = iota
	// Hero loads at once with high priority: the largest image above the fold.
	Hero
)

// PictureProps configures a Picture.
type PictureProps struct {
	Photo images.Ref
	// Alt describes the photo. Leave it empty only with Decorative set.
	Alt string
	// Decorative marks a photo that adds nothing a reader would miss.
	Decorative bool
	Layout     Layout
	Priority   Priority
	// Class styles the <img>; for kit components, not pages.
	Class string
}

// formats in the order the browser should try them; the last is the <img>.
var formats = []images.Format{images.AVIF, images.WebP, images.JPEG}

// fallbackWidth is the <img src> width for browsers without srcset support.
const fallbackWidth = 1200

// Picture is the site's only way to show a photo: AVIF and WebP sources and
// an <img> with src, srcset, sizes, intrinsic width and height, and alt.
func Picture(p PictureProps) elem.Node {
	switch {
	case p.Alt == "" && !p.Decorative:
		panic("ui: Picture needs Alt, or Decorative for a purely decorative photo")
	case p.Alt != "" && p.Decorative:
		panic("ui: a Decorative Picture has no Alt")
	}

	sizes := p.Layout.sizes(p.Photo)
	sources, img := encodings(p.Photo)

	kids := make([]elem.Node, 0, len(sources)+1)
	for _, s := range sources {
		kids = append(kids, elem.Source(attrs.Props{
			attrs.Type:  s.mime(),
			"srcset":    srcset(s.variants),
			attrs.Sizes: sizes,
		}))
	}

	props := attrs.Props{
		attrs.Src:    fallback(img.variants).URL,
		"srcset":     srcset(img.variants),
		attrs.Sizes:  sizes,
		attrs.Width:  strconv.Itoa(p.Photo.Width),
		attrs.Height: strconv.Itoa(p.Photo.Height),
		attrs.Alt:    p.Alt,
	}
	if p.Class != "" {
		props[attrs.Class] = p.Class
	}

	switch p.Priority {
	case Hero:
		props["fetchpriority"] = "high"
	case Lazy:
		props[attrs.Loading] = "lazy"
		props["decoding"] = "async"
	}

	return elem.Picture(nil, append(kids, elem.Img(props))...)
}

// encoding is one format of a photo with its variants.
type encoding struct {
	format   images.Format
	variants []images.Variant
}

func (e encoding) mime() string { return "image/" + string(e.format) }

// encodings splits a photo's variants by format: the <source>s in order of
// preference, and the least preferred format present, which is the <img>.
func encodings(photo images.Ref) (sources []encoding, img encoding) {
	byFormat := map[images.Format][]images.Variant{}
	for _, v := range photo.Variants {
		byFormat[v.Format] = append(byFormat[v.Format], v)
	}

	var present []encoding

	for _, f := range formats {
		if len(byFormat[f]) > 0 {
			present = append(present, encoding{format: f, variants: byFormat[f]})
		}
	}

	if len(present) == 0 {
		panic("ui: Picture of a photo without variants")
	}

	return present[:len(present)-1], present[len(present)-1]
}

func srcset(vs []images.Variant) string {
	vs = slices.SortedFunc(slices.Values(vs), func(a, b images.Variant) int { return cmp.Compare(a.Width, b.Width) })

	parts := make([]string, len(vs))
	for i, v := range vs {
		parts[i] = v.URL + " " + strconv.Itoa(v.Width) + "w"
	}

	return strings.Join(parts, ", ")
}

func fallback(vs []images.Variant) images.Variant {
	return slices.MinFunc(vs, func(a, b images.Variant) int {
		return cmp.Compare(abs(a.Width-fallbackWidth), abs(b.Width-fallbackWidth))
	})
}

func abs(n int) int { return max(n, -n) }

// Photographer credits a photo. Website is optional.
type Photographer struct {
	Name    string
	Website string
}

// PhotoCredit wraps a Picture with the photographer's name, shown in a bar
// along its bottom edge on hover (or tap), or while keyboard focus is in the
// photo or the credit. A click elsewhere on the bar goes through to the
// photo's link, which opens the lightbox; only a mouse can click the name. A tap lands where the bar is
// still hidden, so it means the photo, and the lightbox offers the credit.
// Focus needs no pointer events: a tap focuses the photo's link between
// touch and click, and must not make the name the click's target then.
// Without a name there is no bar.
func PhotoCredit(by Photographer, picture elem.Node) elem.Node {
	return photoCredit(by, picture, false)
}

// shownCredit is PhotoCredit for a page's own photo, which opens no
// lightbox: on a touch screen its bar always shows and its name takes a
// tap, or the credit could not be reached there.
func shownCredit(by Photographer, picture elem.Node) elem.Node {
	return photoCredit(by, picture, true)
}

func photoCredit(by Photographer, picture elem.Node, touch bool) elem.Node {
	kids := []elem.Node{picture}

	if by.Name != "" {
		var name elem.Node = elem.Text("Foto: " + by.Name)
		if by.Website != "" {
			class := "pointer-events-none pointer-fine:group-hover:pointer-events-auto"
			if touch {
				class += " pointer-coarse:pointer-events-auto"
			}

			name = elem.A(attrs.Props{
				attrs.Href:   by.Website,
				attrs.Target: "_blank",
				attrs.Rel:    "noopener noreferrer",
				attrs.Class:  class,
			}, name)
		}

		class := "opacity-0 pointer-events-none absolute left-0 bottom-0 right-0 z-10 flex justify-around items-end bg-brown font-system text-black group-hover:opacity-100 group-focus-within:opacity-100"
		if touch {
			class += " pointer-coarse:opacity-100"
		}

		kids = append(kids, elem.Div(attrs.Props{attrs.Class: class}, name))
	}

	return elem.Div(nil, elem.Div(attrs.Props{attrs.Class: "group relative"}, kids...))
}

// pictureOrPlaceholder is Picture, or a plain tinted box where a list has
// no sizes of a photo to show: a draft without one in the admin's preview,
// or an old photo with none of the kind the list draws.
func pictureOrPlaceholder(p PictureProps) elem.Node {
	if len(p.Photo.Variants) == 0 {
		return elem.Div(attrs.Props{attrs.Class: cls(p.Class, "aspect-4/5 bg-brown/20"), attrs.AriaHidden: "true"})
	}

	return Picture(p)
}

// RowKind is the list a row belongs to; the lists differ in photo height
// and text padding.
type RowKind int

// The row kinds. The zero value is invalid.
const (
	_ RowKind = iota
	// RowFacility is a room on /lokaler.
	RowFacility
	// RowEvent is an event in the event list.
	RowEvent
)

func (k RowKind) classes() (photo, text string) {
	switch k {
	case RowFacility:
		return "object-cover h-48 w-full md:h-auto", "w-full h-full p-12 md:w-1/2 lg:flex-1"
	case RowEvent:
		return "object-cover h-1/2 w-full md:h-auto", "w-full px-12 py-8 break-words md:w-1/2 lg:flex-1"
	}

	panic("ui: PhotoRows needs a RowKind")
}

// Row is one photo with its text beside it.
type Row struct {
	Photo images.Ref
	Alt   string
	By    Photographer
	Body  []elem.Node
	// Href makes the photo a link too, for rows that lead to a page; the
	// body must hold a visible link to the same place, since this one is
	// hidden from keyboards and screen readers to avoid saying it twice.
	Href string
}

// PhotoRows lists rows of photo and text, alternating sides and tint so a
// caller cannot get the rhythm wrong. The first photo is the page's hero.
func PhotoRows(kind RowKind, rows ...Row) elem.Node {
	photoClass, textClass := kind.classes()

	out := make([]elem.Node, 0, len(rows))

	for i, r := range rows {
		even := i%2 == 0
		priority := Lazy

		if i == 0 {
			priority = Hero
		}

		pic := pictureOrPlaceholder(PictureProps{Photo: r.Photo, Alt: r.Alt, Layout: LayoutRowPhoto, Priority: priority, Class: photoClass})
		if r.Href != "" {
			pic = hiddenLink(r.Href, pic)
		}

		out = append(out, elem.Div(attrs.Props{
			attrs.Class: cls("w-full flex flex-wrap",
				onClass(even, "bg-brown/20 flex-row-reverse md:pl-12"),
				onClass(!even, "flex-row")),
		},
			elem.Div(attrs.Props{attrs.Class: textClass}, r.Body...),
			// Drawn first but last in the markup, so Tab reaches the row's
			// title before the photo's credit. The cap keeps an event's card
			// within images.Card's SharpWidth.
			elem.Div(attrs.Props{attrs.Class: "order-first w-full md:w-1/2 lg:w-1/3 lg:max-w-192"},
				elem.Div(attrs.Props{attrs.Class: cls("w-full md:h-auto", onClass(!even, "float-right"))},
					PhotoCredit(r.By, pic))),
		))
	}

	return elem.Div(attrs.Props{attrs.Class: "w-full flex flex-col"}, out...)
}

// hiddenLink makes a photo clickable for pointer users only; the visible
// title link next to it is the one keyboards and screen readers get.
func hiddenLink(href string, picture elem.Node) elem.Node {
	return elem.A(attrs.Props{attrs.Href: href, attrs.Class: "block", attrs.Tabindex: "-1", attrs.AriaHidden: "true"}, picture)
}

// Backdrop fills the screen with a photo that stays put while the page
// scrolls, as CSS background-attachment: fixed does, but as a real
// <picture> the browser can pick and prioritise. The image is fixed to the
// viewport and clip-path cuts it to this block. iOS WebKit, the only engine
// with -webkit-touch-callout, never fixed a background: there it covered
// this block and scrolled with it, and so it does here. Title is the page's
// <h1>, for readers and search engines only: the photo is the visible
// content.
func Backdrop(title string, photo images.Ref) elem.Node {
	return elem.Div(attrs.Props{attrs.Class: "relative h-screen flex flex-col justify-center [clip-path:inset(0)]"},
		elem.H1(attrs.Props{attrs.Class: "sr-only"}, elem.Text(title)),
		Picture(PictureProps{
			Photo:      photo,
			Decorative: true,
			Layout:     LayoutFullscreen,
			Priority:   Hero,
			Class:      "fixed inset-0 h-screen w-screen max-w-none object-cover supports-[-webkit-touch-callout:none]:absolute supports-[-webkit-touch-callout:none]:h-full",
		}),
	)
}
