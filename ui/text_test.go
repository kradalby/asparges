package ui

import (
	"testing"

	"github.com/chasefleming/elem-go"
	"github.com/kradalby/kra/golden"
	"github.com/stretchr/testify/require"
)

func TestText(t *testing.T) {
	for want, got := range map[string]elem.Node{
		`<div class="flex flex-col md:px-24"><p></p></div>`: Container(elem.P(nil)),
		`<h1 class="text-center py-6 text-4xl font-medium font-display text-tre md:text-left md:text-6xl lg:pt-12">Om gården &amp; oss</h1>`:           Headline("Om gården & oss"),
		`<h2 class="mt-16 text-center py-6 text-4xl font-medium font-display text-tre md:text-left md:text-6xl lg:pt-12">Tidligere arrangementer</h2>`: SectionHeading("Tidligere arrangementer"),
		`<p class="pb-4 text-xl text-sort">Lær å bake &lt;takker&gt;.</p>`:                                                                             Lead("Lær å bake <takker>."),
	} {
		require.Equal(t, want, got.Render())
	}
}

func TestButtonLink(t *testing.T) {
	golden.HTML(t, "buttonlink", ButtonLink(ButtonLinkProps{Href: "/arrangementer/2026/julemarked", Label: "Les mer", AriaLabel: "Les mer om Julemarked"}).Render())

	external := ButtonLink(ButtonLinkProps{Href: "https://fabnite.com/x", Label: "Billetter", External: true}).Render()
	require.Contains(t, external, `rel="noopener noreferrer" target="_blank"`)
	require.NotContains(t, external, "aria-label")
}

func TestContactLink(t *testing.T) {
	golden.HTML(t, "contactlink", ContactLink().Render())
}

func TestInfoLine(t *testing.T) {
	golden.HTML(t, "infoline", elem.Fragment(
		InfoLine(IconPhone, "Telefon", "+47 90 91 98 12", "tel:+4790919812"),
		InfoLine(IconLocation, "Adresse", "Østbyveien 75, 3280 Tjodalyng", ""),
	).Render())
}

// Every icon constant names an embedded file (static.Assets.URL panics otherwise).
func TestIconsAreEmbedded(t *testing.T) {
	for _, i := range []Icon{
		IconBryllup, IconMinnestund, IconDaap, IconJulebord, IconBursdag, IconKonferanse,
		IconFeiring, IconNyttaar, IconVitnemaal, IconKonfirmasjon, IconPhone, IconMail, IconLocation,
	} {
		require.Contains(t, IconImage(i, "x").Render(), `alt="x"`)
	}
}

func TestCls(t *testing.T) {
	require.Equal(t, "a c", cls("a", onClass(false, "b"), "", onClass(true, "c")))
	require.Empty(t, cls())
}
