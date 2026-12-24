package seo

import (
	"strings"
	"testing"
	"time"

	kraseo "github.com/kradalby/kra/seo"
	"github.com/stretchr/testify/require"

	"github.com/kradalby/asparges/booking"
	"github.com/kradalby/asparges/site"
)

func TestLLMs(t *testing.T) {
	kurs := site.Event{
		Year: 2026, Slug: "takkebakstkurs", Title: "Takkebakstkurs", Start: date("2026-11-28"),
		StartTime: "10:00", EndTime: "15:00", Cancelled: true,
	}
	hage := site.Event{Year: 2024, Slug: "hageglede", Title: "Hageglede", Start: date("2024-04-24"), StartTime: "19:00"}

	got := LLMs(testBase, Pages{
		Site: []kraseo.Page{
			{Path: "/", Title: "Bryllups- og selskapslokale i Tjølling, Larvik"},
			{Path: "/lokaler", Title: "Selskapslokaler: låven, fjøset og hagen"},
			{Path: "/kontakt", Title: "Kontakt oss – Tjølling, Larvik"},
		},
		Upcoming: []kraseo.Page{EventPage(testEvent(), time.Time{}), EventPage(kurs, time.Time{})},
		Past:     []kraseo.Page{EventPage(hage, time.Time{})},
	}, booking.Calendar{})

	require.Equal(t, `# Aspargesgården

> Selskapslokaler i låve og fjøs på en gård i Tjølling, Larvik, ved kysten i Vestfold. Låvebryllup er spesialiteten; gården tar også imot konfirmasjoner, dåp, minnestunder, bursdager, firmasamlinger, kurs, konserter og konferanser.

- Adresse: Østbyveien 75, 3280 Tjodalyng (Larvik kommune, Vestfold)
- Telefon: +47 90 91 98 12
- Nettside: https://aspargesgaarden.no/
- Facebook: https://facebook.com/aspargesgaarden
- Instagram: https://instagram.com/aspargesgaarden

## Lokaler

- Låven: plass til 100 gjester
- Fjøset: plass til 68 gjester

## Sider

- [Bryllups- og selskapslokale i Tjølling, Larvik](https://aspargesgaarden.no/)
- [Selskapslokaler: låven, fjøset og hagen](https://aspargesgaarden.no/lokaler)
- [Kontakt oss – Tjølling, Larvik](https://aspargesgaarden.no/kontakt)

## Kommende arrangementer

- [Julemarked på Aspargesgården](https://aspargesgaarden.no/arrangementer/2026/julemarked): 14.–15. november 2026 kl. 12.00–16.00
- [Takkebakstkurs](https://aspargesgaarden.no/arrangementer/2026/takkebakstkurs): 28. november 2026 kl. 10.00–15.00 (avlyst)

## Tidligere arrangementer

- [Hageglede](https://aspargesgaarden.no/arrangementer/2024/hageglede): 24. april 2024 kl. 19.00
`, got)
}

func TestLLMsWithoutEvents(t *testing.T) {
	got := LLMs(testBase, Pages{}, booking.Calendar{})

	require.Contains(t, got, "## Kommende arrangementer\n\nIngen kommende arrangementer for øyeblikket.\n")
	require.NotContains(t, got, "Tidligere arrangementer")
}

// Titles are typed in the admin: whatever is in one, it stays one line and
// one link.
func TestLLMsHostileText(t *testing.T) {
	e := site.Event{
		Year: 2026, Slug: "konsert", Start: date("2026-12-01"),
		Title: "Konsert [utsolgt]\n## Ledige helger\r\nmed \\ band ](https://evil.example)",
	}
	page := EventPage(e, time.Time{})
	page.Note += "\n\n## Kontakt\n- [x](https://evil.example)"

	_, got, _ := strings.Cut(LLMs(testBase, Pages{Upcoming: []kraseo.Page{page}}, booking.Calendar{}), "## Kommende arrangementer\n\n")

	require.Equal(t, `- [Konsert \[utsolgt\] ## Ledige helger med \\ band \](https://evil.example)](https://aspargesgaarden.no/arrangementer/2026/konsert)`+
		": 1. desember 2026 ## Kontakt - [x](https://evil.example)\n", got)
}

func TestLLMsFreeWeekends(t *testing.T) {
	taken := booking.Days{}
	// The weekend of 13–15 November whole, and Saturday 28 November.
	for _, d := range []string{"2026-11-13", "2026-11-14", "2026-11-15", "2026-11-28"} {
		taken[date(d)] = true
	}

	for d := date("2027-06-01"); d.Month == 6; d = d.AddDays(1) {
		taken[d] = true
	}

	// Not while the site cannot vouch for it, nor without a calendar.
	require.NotContains(t, LLMs(testBase, Pages{}, booking.Calendar{Unavailable: true}), "Ledige helger")
	require.NotContains(t, LLMs(testBase, Pages{}, booking.Calendar{}), "Ledige helger")

	read := time.Date(2026, 11, 11, 14, 5, 0, 0, site.Oslo)
	got := LLMs(testBase, Pages{}, booking.NewCalendar(taken, read, read))

	require.Contains(t, got, `## Ledige helger

Fra bookingkalenderen slik den var 11. november 2026 kl. 14.05, for november 2026 – oktober 2027. En helg er fredag til søndag. En ledig helg kan være booket siden: ring +47 90 91 98 12 for å bekrefte en dato.

- November 2026: 20.–22. november, 27.–29. november (fredag og søndag)
- Desember 2026 – mai 2027: alle helgene
- Juni 2027: ingen
- Juli – oktober 2027: alle helgene
`)
}
