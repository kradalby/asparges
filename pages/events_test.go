package pages

import (
	"strings"
	"testing"
	"time"

	"github.com/kradalby/kra/golden"
	"github.com/stretchr/testify/require"

	"github.com/kradalby/asparges/images"
	"github.com/kradalby/asparges/site"
)

// testNow is a Tuesday before the 2026 Christmas market.
var testNow = time.Date(2026, 11, 10, 12, 0, 0, 0, site.Oslo)

func date(s string) site.Date {
	d, err := site.ParseDate(s)
	if err != nil {
		panic(err)
	}

	return d
}

// testPhoto is a 1600×1200 photo with centred crops.
func testPhoto(c byte, alt string) site.Photo {
	p := site.Photo{
		ID: int64(c), SHA256: strings.Repeat(string(c), 64), MIME: "image/jpeg", Width: 1600, Height: 1200, Alt: alt,
		Crops: map[images.Kind]images.Rect{},
	}

	for _, k := range []images.Kind{images.Card, images.Banner} {
		r, err := images.DefaultCrop(k, p.Width, p.Height)
		if err != nil {
			panic(err)
		}

		p.Crops[k] = r
	}

	return p
}

// testEvents covers what pages show differently: a coming event with every
// field, one without a summary, a past one with a ticket link, and a
// cancelled one.
func testEvents() []site.Event {
	main := testPhoto('a', "Bålfat på gårdsplassen")
	main.Photographer = &site.Photographer{ID: 1, Name: "Marianne Ous", URL: "https://www.instagram.com/marianneous"}
	extra := testPhoto('b', "Julepyntet låve")
	kurs := testPhoto('c', "Anita Saga ved bakebordet")
	kurs.Crops = nil // no crop chosen: centred ones
	bettan := testPhoto('d', "Bettan synger")
	gourmet := testPhoto('e', "Dekket langbord")

	return []site.Event{
		{
			ID: 1, Year: 2026, Slug: "julemarked", Title: "Julemarked på Aspargesgården",
			Summary: "Mer enn 30 utstillere, kafé med hjemmebakst og bålfat på tunet.",
			BodyMD:  "# Velkommen til Julemarked på Aspargesgården!\n\nBli med oss.\n\n## Høydepunkter\n\n- Kafé\n- Bålfat\n\n> **Velkommen!**",
			Start:   date("2026-11-14"), StartTime: "12:00", End: date("2026-11-15"), EndTime: "16:00",
			PriceText: "Gratis inngang", TicketURL: "https://fabnite.com/julemarked",
			ShowInMenu: true, Status: site.Published, MainPhoto: &main, ExtraPhotos: []site.Photo{extra},
		},
		{
			ID: 2, Year: 2026, Slug: "takkebakstkurs-med-anita-saga", Title: "Takkebakstkurs med Anita Saga",
			BodyMD: "Invitasjon til takkebakstkurs på Aspargesgården i Tjølling.\n\n**Kursdatoer:**\n\n- 31. oktober\n\n**Sted:** Bryggerhuset på Aspargesgården.",
			Start:  date("2026-10-31"), StartTime: "10:00", EndTime: "15:00",
			ExtraDates: []site.Date{date("2026-11-28"), date("2026-11-29")},
			Status:     site.Published, MainPhoto: &kurs,
		},
		{
			ID: 3, Year: 2024, Slug: "varkonsert-med-bettan", Title: "Vårkonsert med Bettan",
			BodyMD: "Velkommen til en herlig vårkonsert.", Start: date("2024-05-29"), StartTime: "18:30",
			TicketURL: "https://fabnite.com/bettan", Status: site.Published, MainPhoto: &bettan,
		},
		{
			ID: 4, Year: 2024, Slug: "gourmetaften", Title: "Gourmetaften",
			BodyMD: "Landlig sjarm.", Start: date("2024-10-01"), Cancelled: true,
			Status: site.Published, MainPhoto: &gourmet,
		},
	}
}

func TestEvents(t *testing.T) {
	got := Events(testSite, testEvents(), testNow).Render()

	golden.HTML(t, "events", got)

	upcoming, past, ok := strings.Cut(got, "Tidligere arrangementer")
	require.True(t, ok)
	require.Contains(t, upcoming, "Julemarked på Aspargesgården")
	require.Contains(t, upcoming, "Takkebakstkurs med Anita Saga")
	require.Contains(t, past, "Vårkonsert med Bettan")
	require.Contains(t, past, "Gourmetaften")
	require.Less(t, strings.Index(upcoming, "Julemarked på"), strings.Index(upcoming, "Takkebakstkurs"), "soonest first: the course's next day is 28 November")
	require.NotContains(t, got, "Ingen kommende arrangementer")

	require.Contains(t, got, "/"+strings.Repeat("a", 64)+"/card-")
	require.Contains(t, got, "/"+strings.Repeat("c", 64)+"/card-", "no card crop: its centred one")
}

func TestEventsTeaserFallsBackToTheText(t *testing.T) {
	got := Events(testSite, testEvents(), testNow).Render()

	require.Contains(t, got, ">Mer enn 30 utstillere, kafé med hjemmebakst og bålfat på tunet.</p>")
	require.Contains(t, got, ">Invitasjon til takkebakstkurs på Aspargesgården i Tjølling. Sted: Bryggerhuset på Aspargesgården.</p>")
}

// The admin's "i listen" preview: a fresh draft has no title, date or
// photo yet, and is shown first among what is coming.
func TestEventsDraftPreview(t *testing.T) {
	draft := site.Event{ID: 99, Summary: "Ny kladd uten noe annet"}

	got := Events(testSite, append(testEvents(), draft), testNow).Render()

	upcoming, _, ok := strings.Cut(got, "Tidligere arrangementer")
	require.True(t, ok)
	require.Less(t, strings.Index(upcoming, "Ny kladd uten noe annet"), strings.Index(upcoming, "Julemarked på"))
	require.Contains(t, upcoming, `aspect-4/5 bg-brown/20`, "a placeholder holds the photo's place")
}

func TestEventsWithNothingComing(t *testing.T) {
	past := testEvents()[2:]

	require.Contains(t, Events(testSite, past, testNow).Render(),
		">Ingen kommende arrangementer for øyeblikket. Se tidligere arrangementer nedenfor for et inntrykk av hva som kan komme.</p>")

	empty := Events(testSite, nil, testNow).Render()
	require.Contains(t, empty, ">Ingen kommende arrangementer for øyeblikket.</p>")
	require.NotContains(t, empty, "Tidligere arrangementer")
}

func TestEvent(t *testing.T) {
	got := Event(testSite, testEvents()[0], testNow).Render()

	golden.HTML(t, "event", got)
	require.Contains(t, got, `<link href="https://aspargesgaarden.no/arrangementer/2026/julemarked" rel="canonical">`)
	require.Contains(t, got, `<meta content="14.–15. november 2026 på Aspargesgården i Tjølling, Larvik: Mer enn 30 utstillere, kafé med hjemmebakst og bålfat på tunet." name="description">`)
	require.Contains(t, got, `href="https://fabnite.com/julemarked"`)
	require.Contains(t, got, "/"+strings.Repeat("a", 64)+"/banner-")
	require.Contains(t, got, "/"+strings.Repeat("b", 64)+"/full-")
	require.Contains(t, got, "Foto: Marianne Ous")
	require.Contains(t, got, `<p class="pb-4 text-xl text-sort">Mer enn 30`)
	require.NotContains(t, got, "Arrangementet er")
}

// A poster sits whole after the opening words and is the share image; the
// banner stays the main photo.
func TestEventPoster(t *testing.T) {
	e := testEvents()[0]
	poster := testPhoto('f', "Plakat: julemarked 14.–15. november")
	e.Poster = &poster

	got := Event(testSite, e, testNow).Render()
	require.Contains(t, got, "/"+strings.Repeat("a", 64)+"/banner-")
	require.Contains(t, got, `alt="Plakat: julemarked 14.–15. november"`)
	require.Less(t, strings.Index(got, "Mer enn 30 utstillere, kafé"), strings.Index(got, `alt="Plakat`), "after the lead")
	require.Regexp(t, `<meta content="https://aspargesgaarden.no/img/v[0-9]+/`+strings.Repeat("f", 64)+`/full-[0-9a-f]{16}-1600.jpg" property="og:image">`, got)
}

// A photo too tall for any whole size is left out, as poster or further
// photo, and the page still renders.
func TestEventSkipsAPhotoWithoutSizes(t *testing.T) {
	e := testEvents()[0]
	tall := testPhoto('9', "For høy")
	tall.Width, tall.Height, tall.Crops = 480, 20000, nil
	e.Poster = &tall
	e.ExtraPhotos = append([]site.Photo{tall}, e.ExtraPhotos...)

	got := Event(testSite, e, testNow).Render()
	require.NotContains(t, got, strings.Repeat("9", 64)+"/full-")
	require.Contains(t, got, `data-gallery="`, "the other photos stay")
}

// Further photos are a gallery with its lightbox; an event without them
// loads no script.
func TestEventGallery(t *testing.T) {
	events := testEvents()
	require.NotEmpty(t, events[0].ExtraPhotos)

	got := Event(testSite, events[0], testNow).Render()
	require.Contains(t, got, `data-gallery="`)
	require.Contains(t, got, "/static/gallery.js")

	events[0].ExtraPhotos = nil
	require.NotContains(t, Event(testSite, events[0], testNow).Render(), "gallery.js")
}

func TestEventWithoutSummaryHasNoLead(t *testing.T) {
	got := Event(testSite, testEvents()[1], testNow).Render()

	require.NotContains(t, got, "text-xl")
	// Search results name its last day too, so it is not read as over after its first.
	require.Contains(t, got, `<title>Takkebakstkurs med Anita Saga – 31. oktober – 29. november 2026 | `)
	require.Contains(t, got, `<meta content="31. oktober – 29. november 2026 på Aspargesgården i Tjølling, Larvik: Invitasjon til takkebakstkurs`)
	require.Contains(t, got, "<strong class=\"font-bold\">Datoer:</strong> 31. oktober, 28. november og 29. november 2026 kl. 10.00–15.00")
}

// A body without a paragraph gives no teaser: the description ends with
// where, not a colon.
func TestEventWithoutProseEndsAtTheVenue(t *testing.T) {
	e := testEvents()[0]
	e.Summary, e.BodyMD = "", "## Program\n\n- Boder\n- Kafé"

	got := Event(testSite, e, testNow).Render()
	require.Contains(t, got, `<meta content="14.–15. november 2026 på Aspargesgården i Tjølling, Larvik" name="description">`)
}

// A past event stays at its address, says it is over and sells nothing.
func TestEventOver(t *testing.T) {
	e := testEvents()[0]

	during := Event(testSite, e, time.Date(2026, 11, 15, 23, 59, 0, 0, testNow.Location())).Render()
	require.NotContains(t, during, "Arrangementet er over")
	require.Contains(t, during, "fabnite.com/julemarked")

	after := Event(testSite, e, time.Date(2026, 11, 16, 0, 0, 0, 0, testNow.Location())).Render()
	require.Contains(t, after, "Arrangementet er over.")
	require.NotContains(t, after, "fabnite.com/julemarked")
	require.Contains(t, after, "Gratis inngang", "the price stays for the record")
}

// The admin previews drafts that break every publish rule.
func TestEventDraftPreview(t *testing.T) {
	empty := Event(testSite, site.Event{}, testNow).Render()
	require.Contains(t, empty, "<h1")
	require.NotContains(t, empty, "<picture>")

	undated := Event(testSite, site.Event{Title: "Kladd", TicketURL: "https://fabnite.com/kladd"}, testNow).Render()
	require.NotContains(t, undated, "Arrangementet er over")
	require.Contains(t, undated, "fabnite.com/kladd")

	undescribed := testPhoto('a', "")
	got := Event(testSite, site.Event{Title: "Kladd", MainPhoto: &undescribed, ExtraPhotos: []site.Photo{undescribed}}, testNow).Render()
	require.Equal(t, 2, strings.Count(got, `alt="`+fallbackAlt+`"`))

	// An end typed before the start would be a run from year 1: a node a day.
	preview := testSite
	preview.Preview = true
	endOnly := site.Event{Title: "Kladd", End: site.Date{Year: 2026, Month: 11, Day: 15}}
	require.NotContains(t, Event(preview, endOnly, testNow).Render(), "application/ld+json")
}

func TestEventCancelled(t *testing.T) {
	e := testEvents()[0]
	e.Cancelled = true

	got := Event(testSite, e, testNow).Render()
	require.Contains(t, got, "Arrangementet er avlyst.")
	require.NotContains(t, got, "fabnite.com/julemarked")
	require.Equal(t, 1, strings.Count(got, "Arrangementet er"))

	// Search results show the head, not the page's notice.
	require.Contains(t, got, "<title>Avlyst: Julemarked på Aspargesgården – 14.–15. november 2026 | Aspargesgården</title>")
	require.Contains(t, got, `<meta content="Avlyst. 14.–15. november 2026 på Aspargesgården i Tjølling, Larvik: `)
}
