package ui

import (
	"strings"
	"testing"

	"github.com/chasefleming/elem-go"
	"github.com/kradalby/kra/golden"
	"github.com/stretchr/testify/require"
)

func testEventItem() EventItem {
	return EventItem{
		Href:      "/arrangementer/2026/julemarked",
		Title:     "Julemarked på Aspargesgården",
		DateLabel: "Dato:",
		DateLine:  "14.–15. november 2026 kl. 12.00–16.00 på Aspargesgården",
		Date:      "14. november 2026",
		Day:       "2026-11-14",
		Summary:   "Mer enn 30 utstillere, kafé og bålfat.",
		Photo:     testPhoto(),
		Alt:       "Bålfat på gårdsplassen",
		By:        Photographer{Name: "Marianne Ous"},
	}
}

func TestEventRows(t *testing.T) {
	cancelled := testEventItem()
	cancelled.Cancelled = true
	cancelled.Summary = ""

	got := EventRows(testEventItem(), cancelled).Render()

	golden.HTML(t, "eventrows", got)
	require.Equal(t, 1, strings.Count(got, ">Avlyst<"))
	require.Equal(t, 1, strings.Count(got, "Mer enn 30 utstillere"), "no empty summary paragraph")
}

// The photo links to the event for a mouse; keyboards and screen readers get
// the title and the button, not a third copy of the same link.
func TestEventRowsPhotoLinkIsHidden(t *testing.T) {
	got := EventRows(testEventItem()).Render()

	require.Contains(t, got, `<a aria-hidden="true" class="block" href="/arrangementer/2026/julemarked" tabindex="-1"><picture>`)
	require.Contains(t, got, `<a aria-label="Les mer om Julemarked på Aspargesgården"`)
}

func TestEventCards(t *testing.T) {
	cancelled := testEventItem()
	cancelled.Cancelled = true

	got := EventCards(testEventItem(), cancelled).Render()

	golden.HTML(t, "eventcards", got)
	require.Equal(t, 2, strings.Count(got, "<h3"))
	require.Equal(t, 1, strings.Count(got, ">Avlyst<"))
	require.NotContains(t, got, "fetchpriority", "past events are never the page's main image")
}

func TestEventBanner(t *testing.T) {
	got := EventBanner(testPhoto(), "Bålfat på gårdsplassen", Photographer{Name: "Marianne Ous"}).Render()

	golden.HTML(t, "eventbanner", got)
	require.Contains(t, got, `fetchpriority="high"`)
	require.Contains(t, got, `sizes="(min-width: 56rem) 56rem, 100vw"`)
}

func TestEventPoster(t *testing.T) {
	got := EventPoster(testPhoto(), "Plakat: julemarked 14.–15. november", Photographer{}).Render()

	golden.HTML(t, "eventposter", got)
	require.Contains(t, got, `href="/img/x-1600.jpeg"`, "links the largest file")
	require.Contains(t, got, `loading="lazy"`)
}

func TestEventColumn(t *testing.T) {
	golden.HTML(t, "eventcolumn", EventColumn(Headline("Julemarked"), elem.P(nil, elem.Text("Tekst"))).Render())
}

func TestEventNotice(t *testing.T) {
	golden.HTML(t, "eventnotice-over", EventNotice(NoticeOver).Render())
	golden.HTML(t, "eventnotice-cancelled", EventNotice(NoticeCancelled).Render())
	require.Panics(t, func() { EventNotice(0) })
}

func TestEventFacts(t *testing.T) {
	golden.HTML(t, "eventfacts", EventFacts(EventFactsProps{
		DateLabel: "Dato:",
		DateLine:  "1. desember 2025 kl. 19.00 på Aspargesgården",
		Price:     "695,-",
		TicketURL: "https://fabnite.com/no/events/julekonsert",
	}).Render())

	bare := EventFacts(EventFactsProps{DateLabel: "Dato:", DateLine: "x"}).Render()
	require.NotContains(t, bare, "Pris:")
	require.NotContains(t, bare, "<a")
}
