package ui

import (
	"strings"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"

	"github.com/kradalby/asparges/static"
)

// Container is the page column: full width on a phone, inset from md.
func Container(kids ...elem.Node) elem.Node {
	return elem.Div(attrs.Props{attrs.Class: "flex flex-col md:px-24"}, kids...)
}

// headlineClass is the site's one large heading look: the page title,
// every event's title in the list and "Tidligere arrangementer".
const headlineClass = "text-center py-6 text-4xl font-medium font-display text-tre md:text-left md:text-6xl lg:pt-12"

// Headline is the page's <h1> in the display font. A page has exactly one
// (pages_test.go checks); a second heading in the same look must be an <h2>.
func Headline(text string) elem.Node {
	return elem.H1(attrs.Props{attrs.Class: headlineClass}, elem.Text(text))
}

// SectionHeading opens a second part of a page in the Headline's look, as
// an <h2>, since the page has its one <h1>.
func SectionHeading(text string) elem.Node {
	return elem.H2(attrs.Props{attrs.Class: "mt-16 " + headlineClass}, elem.Text(text))
}

// Lead is the short opening text of a page, larger than the body text.
func Lead(text string) elem.Node {
	return elem.P(attrs.Props{attrs.Class: "pb-4 text-xl text-sort"}, elem.Text(text))
}

// ButtonLinkProps configures a ButtonLink.
type ButtonLinkProps struct {
	Href  string
	Label string
	// AriaLabel names the target where Label alone is vague ("Les mer");
	// it must start with Label so speech input still finds the button.
	AriaLabel string
	// External opens another site in a new tab.
	External bool
}

// ButtonLink is a link that looks like a button: the one thing a reader
// should do next.
func ButtonLink(p ButtonLinkProps) elem.Node {
	a := attrs.Props{
		attrs.Href:  p.Href,
		attrs.Class: "inline-block mt-2 px-6 py-3 bg-mose text-white text-sm font-bold uppercase tracking-wide hover:bg-mork-eukalyptus",
	}
	if p.AriaLabel != "" {
		a[attrs.AriaLabel] = p.AriaLabel
	}

	if p.External {
		a[attrs.Target] = "_blank"
		a[attrs.Rel] = "noopener noreferrer"
	}

	return elem.A(a, elem.Text(p.Label))
}

// ContactLink is the "Ta kontakt" button that leads to the contact page,
// centred under the text it closes: a brush stroke with its words as text.
func ContactLink() elem.Node {
	return elem.Div(attrs.Props{attrs.Class: "py-3"},
		elem.A(attrs.Props{
			attrs.Href:  "/kontakt",
			attrs.Class: "mx-auto flex w-36 aspect-[1026/358] items-center justify-center bg-[url(/static/brush-stroke.png)] bg-contain bg-no-repeat text-sort text-base uppercase tracking-wider hover:brightness-90 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-sort lg:w-44 lg:text-lg",
		}, elem.Text("Ta kontakt")))
}

// InfoLine is one fact with its icon, as the contact details. Label names
// the icon for readers who cannot see it ("Telefon"). A non-empty href makes
// the text a link ("tel:+47…"), so a phone can call the number.
func InfoLine(icon Icon, label, text, href string) elem.Node {
	var value elem.Node = elem.Text(text)
	if href != "" {
		value = elem.A(attrs.Props{attrs.Href: href}, value)
	}

	return elem.Div(attrs.Props{attrs.Class: "p-2 md:pl-0"},
		elem.Img(attrs.Props{attrs.Src: static.Assets.URL(string(icon)), attrs.Alt: label, attrs.Class: "w-12 pr-2 inline-block"}),
		elem.P(attrs.Props{attrs.Class: "inline-block text-sort text-lg font-bold"}, value),
	)
}

// Icon is an embedded pictogram (static/files). Only these exist, so a page
// cannot point at a missing file.
type Icon string

// The icons.
const (
	IconBryllup      Icon = "bryllup.svg"
	IconMinnestund   Icon = "minnestund.svg"
	IconDaap         Icon = "daap.svg"
	IconJulebord     Icon = "julebord.svg"
	IconBursdag      Icon = "bursdag.svg"
	IconKonferanse   Icon = "konferanse.svg"
	IconFeiring      Icon = "feiring.svg"
	IconNyttaar      Icon = "nyttaar.svg"
	IconVitnemaal    Icon = "vitnemaal.svg"
	IconKonfirmasjon Icon = "konfirmasjon.svg"
	IconPhone        Icon = "tlf.svg"
	IconMail         Icon = "mail.svg"
	IconLocation     Icon = "location.svg"
)

// IconImage shows an icon as wide as its box: the files have no size of
// their own. Alt says what it stands for.
func IconImage(icon Icon, alt string) elem.Node {
	return elem.Img(attrs.Props{attrs.Src: static.Assets.URL(string(icon)), attrs.Alt: alt})
}

// cls joins class fragments, skipping empty ones. elem-go escapes attribute
// values itself, so nothing here escapes (escaping twice would corrupt them).
func cls(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}

	return strings.Join(out, " ")
}

// onClass returns class when cond holds, for cls("a", onClass(x, "b")).
func onClass(cond bool, class string) string {
	if cond {
		return class
	}

	return ""
}
