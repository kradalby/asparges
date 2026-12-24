package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/chasefleming/elem-go"
	"github.com/kradalby/kra/golden"
	"github.com/stretchr/testify/require"

	"github.com/kradalby/asparges/seo"
	"github.com/kradalby/asparges/static"
)

func testPage(path string) string {
	return Page(PageProps{
		BaseURL: "https://aspargesgaarden.no",
		Meta:    Meta{Title: "Selskapslokaler", Description: "Lokaler & mat", Path: path},
		Menu:    testMenu,
		Umami:   testUmami,
	}, Container(Headline("Selskapslokaler"), elem.P(nil, elem.Text("Tekst")))).Render()
}

func TestPage(t *testing.T) {
	golden.HTML(t, "page", testPage("/lokaler"))
}

// A page without a photo of its own previews as the site.
func TestPageWithoutImageUsesTheDefault(t *testing.T) {
	got := testPage("/lokaler")

	require.Contains(t, got, `<meta content="https://aspargesgaarden.no`+seo.DefaultImage().URL+`" property="og:image">`)
	require.Contains(t, got, `<meta content="summary_large_image" name="twitter:card">`)
}

func TestPageWithoutAddressHasNoCanonical(t *testing.T) {
	require.NotContains(t, testPage(""), `rel="canonical"`)
}

// The lightbox script loads once on a page with galleries and not at all on
// one without, whatever the page author wrote.
func TestPageLoadsLightboxOnlyWithGallery(t *testing.T) {
	script := `<script defer src="` + static.Assets.URL("gallery.js") + `"></script>`
	page := func(body ...elem.Node) string {
		return Page(PageProps{BaseURL: "https://aspargesgaarden.no", Meta: Meta{Title: "x"}}, body...).Render()
	}

	require.NotContains(t, testPage("/"), "gallery.js")
	require.NotContains(t, page(Gallery(GalleryPage)), "gallery.js", "an empty gallery has nothing to open")
	require.Equal(t, 1, strings.Count(page(Container(Gallery(GalleryPage, testGallery...), Gallery(GalleryColumn, testGallery[:1]...))), script))
}

// The display font is preloaded only where a heading uses it.
func TestPagePreloadsOnlyFontsInUse(t *testing.T) {
	preloads := func(body ...elem.Node) int {
		return strings.Count(Page(PageProps{BaseURL: "https://aspargesgaarden.no", Meta: Meta{Title: "x"}}, body...).Render(), `rel="preload"`)
	}
	all := static.Assets.FontURLs("site.css")

	require.True(t, slices.ContainsFunc(all, func(u string) bool { return strings.Contains(u, "Cardillac") }),
		"Page tells the display font by its file name")
	require.Equal(t, len(all), preloads(Container(Headline("Galleri"))))
	require.Equal(t, len(all)-1, preloads(Backdrop("Forside", testPhoto())))
}

// Umami's script comes from Umami's own host, the one origin the CSP allows
// for it.
func TestPageLoadsUmami(t *testing.T) {
	require.Contains(t, testPage("/"),
		`<script data-domains="aspargesgaarden.no" data-website-id="00000000-0000-4000-8000-000000000000" defer src="https://umami.kradalby.no/script.js"></script>`)
}

// No site to report to, no tracker: it would only log rejected beacons.
func TestPageWithoutUmami(t *testing.T) {
	page := Page(PageProps{BaseURL: "https://aspargesgaarden.no", Meta: Meta{Title: "x"}}).Render()
	require.NotContains(t, page, "umami")
	require.NotContains(t, page, "data-website-id")
}

// The tracker posts to /api/send next to its own address (Umami v2, unless
// data-host-url says otherwise); CSP must let both through, and only them.
func TestUmamiFitsTheCSP(t *testing.T) {
	beacon := umamiScript[:strings.LastIndex(umamiScript, "/")] + "/api/send"

	require.True(t, ExternalLoadAllowed(testUmami, "script-src", umamiScript))
	require.True(t, ExternalLoadAllowed(testUmami, "connect-src", beacon))
	require.Contains(t, CSP(testUmami), "script-src 'self' "+UmamiOrigin+";")
	require.Contains(t, CSP(testUmami), "connect-src 'self' "+UmamiOrigin+";")

	// Off, the policy holds no Umami origin at all.
	require.NotContains(t, CSP(Umami{}), UmamiOrigin)
	require.False(t, ExternalLoadAllowed(Umami{}, "script-src", umamiScript))
	require.NotContains(t, testPage("/"), "data-host-url", "a beacon host elsewhere would need its own connect-src")
}

var testMenu = []MenuItem{
	{Label: "Lokaler", Href: "/lokaler"},
	{Label: "Arrangementer", Href: "/arrangementer"},
	{Label: "Om gården", Href: "/om-oss"},
}

func TestHeader(t *testing.T) {
	golden.HTML(t, "header", Header(testMenu, "/lokaler").Render())
}

// An event in the menu sits under /arrangementer; only its own page marks
// it, and the list and other events still mark Arrangementer.
func TestHeaderMarksCurrentSection(t *testing.T) {
	menu := append(slices.Clone(testMenu), MenuItem{Label: "Julemarked", Href: "/arrangementer/2026/julemarked"})

	for current, want := range map[string]string{
		"/lokaler":                       `href="/lokaler">Lokaler</a>`,
		"/arrangementer":                 `href="/arrangementer">Arrangementer</a>`,
		"/arrangementer/2026/julemarked": `href="/arrangementer/2026/julemarked">Julemarked</a>`,
		"/arrangementer/2025/julemarked": `href="/arrangementer">Arrangementer</a>`,
	} {
		got := Header(menu, current).Render()

		require.Equal(t, 2, strings.Count(got, `aria-current="page"`), "%s: once in each copy of the menu", current)
		require.Contains(t, got, `aria-current="page" class="font-bold text-sm text-sort uppercase hover:text-brown-text" `+want, current)
	}

	for _, current := range []string{"/", ""} {
		require.NotContains(t, Header(menu, current).Render(), "aria-current", current)
	}
}

// A hidden checkbox toggle cannot be reached by keyboard; the phone menu is
// a named <summary>. The menu comes twice, and each copy must be display:
// none at the other's widths, so a screen reader meets one.
func TestHeaderMenuIsReachable(t *testing.T) {
	got := Header(testMenu, "/").Render()

	require.NotContains(t, got, "<input")
	require.NotContains(t, got, " id=\"")
	require.Equal(t, 2, strings.Count(got, `<nav aria-label="Hovedmeny"`))
	require.Contains(t, got, `<details class="w-full lg:hidden"><summary `)
	require.Contains(t, got, `<nav aria-label="Hovedmeny" class="hidden lg:flex lg:items-center">`)
	require.Contains(t, got, `<span class="sr-only">Meny</span></summary>`)
}

func TestFooter(t *testing.T) {
	golden.HTML(t, "footer", Footer().Render())
}
