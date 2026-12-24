package server

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kradalby/asparges/site"
	"github.com/kradalby/asparges/static"
)

type sitemapDoc struct {
	URLs []struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod"`
	} `xml:"url"`
}

func (f *fixture) sitemap(t *testing.T) sitemapDoc {
	t.Helper()

	rec := f.get(t, "/sitemap.xml")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "application/xml; charset=utf-8", rec.Header().Get("Content-Type"))

	var doc sitemapDoc
	require.NoError(t, xml.Unmarshal(rec.Body.Bytes(), &doc))

	return doc
}

// Every address in the sitemap is a page that answers 200 and calls itself
// by that address; drafts are left out, past events kept.
func TestSitemapListsThePagesThatAnswer(t *testing.T) {
	f := withMarkets(t)

	market, err := f.store.NewestPublishedEvent(t.Context(), "julemarked")
	require.NoError(t, err)

	f.clock.set(oslo("2026-11-10 13:30"))
	require.NoError(t, f.store.SetGallery(t.Context(), []int64{market.MainPhoto.ID}, nil))

	urls := f.sitemap(t).URLs
	paths := make([]string, 0, len(urls))
	lastmod := map[string]string{}

	for _, u := range urls {
		path := strings.TrimPrefix(u.Loc, "https://aspargesgaarden.no")
		paths = append(paths, path)
		lastmod[path] = u.LastMod

		rec := f.get(t, path)
		require.Equal(t, http.StatusOK, rec.Code, path)
		require.Contains(t, rec.Body.String(), `<link href="`+u.Loc+`" rel="canonical">`, path)
	}

	require.Equal(t, []string{
		"/", "/lokaler", "/arrangementer", "/galleri", "/om-oss", "/kontakt",
		"/arrangementer/2026/julemarked", "/arrangementer/2025/julemarked",
	}, paths)

	require.Empty(t, lastmod["/lokaler"], "words in code have no date we can vouch for")
	require.Equal(t, "2026-11-10T12:30:00Z", lastmod["/galleri"])
	require.Equal(t, "2026-11-10T11:00:00Z", lastmod["/arrangementer/2026/julemarked"])
	require.Equal(t, lastmod["/arrangementer/2026/julemarked"], lastmod["/arrangementer"])
}

// An edit moves the event's lastmod, and with it the list's.
func TestSitemapLastmodFollowsEdits(t *testing.T) {
	f := withMarkets(t)

	e, err := f.store.NewestPublishedEvent(t.Context(), "julemarked")
	require.NoError(t, err)

	f.clock.set(oslo("2026-11-11 09:15"))
	e.Summary = "Nå med flere utstillere."
	_, err = f.store.UpdateEvent(t.Context(), e, e.Version)
	require.NoError(t, err)

	for _, u := range f.sitemap(t).URLs {
		if strings.HasSuffix(u.Loc, "/arrangementer/2026/julemarked") || strings.HasSuffix(u.Loc, "/arrangementer") {
			require.Equal(t, "2026-11-11T08:15:00Z", u.LastMod, u.Loc)
		}
	}
}

// An event leaving the list moves the list's lastmod, though every event
// left on it is older.
func TestSitemapLastmodFollowsRemovals(t *testing.T) {
	f := withMarkets(t)
	ctx := t.Context()

	listMod := func() string {
		f.srv.Changed()

		for _, u := range f.sitemap(t).URLs {
			if strings.HasSuffix(u.Loc, "/arrangementer") {
				return u.LastMod
			}
		}

		return ""
	}

	old, err := f.store.PublishedEvent(ctx, 2025, "julemarked")
	require.NoError(t, err)

	f.clock.set(oslo("2026-11-11 09:15"))
	hidden, err := f.store.Unpublish(ctx, old.ID, old.Version)
	require.NoError(t, err)
	require.Equal(t, "2026-11-11T08:15:00Z", listMod())

	pub, err := f.store.Publish(ctx, hidden.ID, hidden.Version)
	require.NoError(t, err)

	f.clock.set(oslo("2026-11-12 09:15"))
	require.NoError(t, f.store.DeleteEvent(ctx, pub.ID, pub.Version))
	require.Equal(t, "2026-11-12T08:15:00Z", listMod())
}

// An event ending changes its page and the list with no edit: their
// lastmod is the Oslo midnight after its last day.
func TestSitemapLastmodFollowsAnEventEnding(t *testing.T) {
	f := withMarkets(t)

	e, err := f.store.NewestPublishedEvent(t.Context(), "julemarked")
	require.NoError(t, err)

	end := e.LastDay().AddDays(1)
	f.clock.set(time.Date(end.Year, end.Month, end.Day, 10, 0, 0, 0, site.Oslo))
	f.srv.Changed()

	want := time.Date(end.Year, end.Month, end.Day, 0, 0, 0, 0, site.Oslo).UTC().Format(time.RFC3339)
	for _, u := range f.sitemap(t).URLs {
		if strings.HasSuffix(u.Loc, "/arrangementer/2026/julemarked") || strings.HasSuffix(u.Loc, "/arrangementer") {
			require.Equal(t, want, u.LastMod, u.Loc)
		}
	}
}

func TestRobots(t *testing.T) {
	rec := withMarkets(t).get(t, "/robots.txt")

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "text/plain; charset=utf-8", rec.Header().Get("Content-Type"))
	require.Contains(t, rec.Body.String(), "User-agent: *\nDisallow: /admin\n")
	require.NotContains(t, rec.Body.String(), "Allow", "everything else is allowed without it")
	require.Contains(t, rec.Body.String(), "Sitemap: https://aspargesgaarden.no/sitemap.xml\n")
	require.Empty(t, rec.Header().Get("X-Robots-Tag"))
}

// The beta site: nothing may be indexed, but the files stay readable.
func TestNoIndex(t *testing.T) {
	f := newFixture(t, false, func(c *Config) { c.NoIndex = true })
	f.publish(t, site.Event{Title: "Julemarked", Start: date("2026-11-14")})

	for _, target := range []string{"/", "/arrangementer/2026/julemarked", "/finnes-ikke", "/facilities", "/robots.txt", "/sitemap.xml", "/llms.txt", "/img/x.jpg", static.Assets.URL("site.css")} {
		rec := f.get(t, target)
		require.Equal(t, "noindex", rec.Header().Get("X-Robots-Tag"), target)
	}

	// The page says what its header says.
	require.Contains(t, f.get(t, "/").Body.String(), `<meta content="noindex" name="robots">`)
	require.NotContains(t, f.get(t, "/").Body.String(), "max-image-preview")
	require.Contains(t, newFixture(t, false).get(t, "/").Body.String(), `<meta content="max-image-preview:large" name="robots">`)

	robots := f.get(t, "/robots.txt").Body.String()
	require.Contains(t, robots, "User-agent: *\nDisallow: /\n")
	require.NotContains(t, robots, "Allow")

	require.Len(t, f.sitemap(t).URLs, 7, "the sitemap is still served")
}

func TestIndexNowKeyFile(t *testing.T) {
	key := "0123456789abcdef0123456789abcdef"
	f := newFixture(t, false, func(c *Config) { c.IndexNowKey = key })

	rec := f.get(t, "/"+key+".txt")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "text/plain; charset=utf-8", rec.Header().Get("Content-Type"))
	require.Equal(t, key, rec.Body.String())

	require.Equal(t, http.StatusNotFound, f.get(t, "/ffffffffffffffffffffffffffffffff.txt").Code)
}

// An admin save reaches IndexNow through Changed alone: the worker works
// out which addresses changed.
func TestChangedPingsIndexNow(t *testing.T) {
	var (
		mu  sync.Mutex
		got [][]string
	)

	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			URLList []string `json:"urlList"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)

		mu.Lock()
		got = append(got, body.URLList)
		mu.Unlock()
	}))
	t.Cleanup(engine.Close)

	f := newFixture(t, false, func(c *Config) {
		c.IndexNowKey, c.IndexNowEndpoint = "0123456789abcdef0123456789abcdef", engine.URL
	})
	e := f.publish(t, site.Event{Title: "Vårkonsert", Start: date("2027-05-19")})

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)

	go func() { done <- f.srv.Run(ctx) }()

	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})

	// Edit until one lands after the worker has its starting point.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		f.clock.set(f.clock.now().Add(time.Minute))
		e.Summary = f.clock.now().String()
		saved, err := f.store.UpdateEvent(t.Context(), e, e.Version)
		if assert.NoError(c, err) {
			e = saved
		}
		f.srv.Changed()

		mu.Lock()
		defer mu.Unlock()

		assert.Contains(c, got, []string{
			"https://aspargesgaarden.no/arrangementer",
			"https://aspargesgaarden.no/arrangementer/2027/varkonsert",
		})
	}, 5*time.Second, 10*time.Millisecond)
}

// An event ending changes its page with no write: IndexNow hears of it at
// the Oslo midnight it ended.
func TestMidnightPingsIndexNow(t *testing.T) {
	var (
		mu  sync.Mutex
		got []string
	)

	engine := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var body struct {
			URLList []string `json:"urlList"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)

		mu.Lock()
		got = append(got, body.URLList...)
		mu.Unlock()
	}))
	t.Cleanup(engine.Close)

	sent := func(path string) bool {
		mu.Lock()
		defer mu.Unlock()

		return slices.Contains(got, "https://aspargesgaarden.no"+path)
	}

	f := newFixture(t, false, func(c *Config) {
		c.IndexNowKey, c.IndexNowEndpoint = "0123456789abcdef0123456789abcdef", engine.URL
	})
	v := f.publish(t, site.Event{Title: "Vårkonsert", Start: date("2026-11-10")})
	// Close enough to midnight that the worker's wait for it is short.
	f.clock.set(oslo("2026-11-10 23:59").Add(59*time.Second + 950*time.Millisecond))

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)

	go func() { done <- f.srv.Run(ctx) }()

	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})

	// Publish until one is sent: the worker then has its starting point.
	var added []string

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		e, err := f.store.CreateEvent(t.Context(), site.Event{
			Title: "Konsert " + strconv.Itoa(len(added)), Start: date("2027-05-19"), MainPhoto: v.MainPhoto,
		})
		require.NoError(c, err)
		e, err = f.store.Publish(t.Context(), e.ID, e.Version)
		if assert.NoError(c, err) {
			added = append(added, e.Path())
		}
		f.srv.Changed()

		assert.True(c, slices.ContainsFunc(added, sent))
	}, 5*time.Second, 20*time.Millisecond)

	// Long enough for a Notify the loop left behind to run before midnight.
	require.Never(t, func() bool { return sent(v.Path()) }, 300*time.Millisecond, 10*time.Millisecond)

	f.clock.set(oslo("2026-11-11 00:01"))
	require.Eventually(t, func() bool { return sent(v.Path()) }, 5*time.Second, 10*time.Millisecond)
}

// Crawlers and arrivals from assistants show up in /metrics with bounded
// labels.
func TestVisitMetrics(t *testing.T) {
	f := newFixture(t, true)

	f.get(t, "/lokaler", "User-Agent", "Mozilla/5.0 (compatible; ClaudeBot/1.0; +claudebot@anthropic.com)")
	f.get(t, "/lokaler?utm_source=chatgpt.com")

	body := f.get(t, "/metrics").Body.String()
	require.Contains(t, body, `asparges_bot_requests_total{agent="claudebot",purpose="ai_training"}`)
	require.Contains(t, body, `asparges_referrals_total{source="chatgpt"}`)
}

// A visit counts once, on the page it ends on: not on each redirect on the
// way, nor on a missing page or a file.
func TestReferralCountsThePageAnswered(t *testing.T) {
	f := newFixture(t, true)
	f.publish(t, site.Event{Title: "Julemarked", Start: date("2026-11-14"), End: date("2026-11-15"), ShowInMenu: true})

	chatgpt := regexp.MustCompile(`(?m)^asparges_referrals_total\{source="chatgpt"\} (\d+)$`)
	count := func() string {
		m := chatgpt.FindStringSubmatch(f.get(t, "/metrics").Body.String())
		require.NotNil(t, m)

		return m[1]
	}

	before := count()

	hops := 0
	for to := "/christmas?utm_source=chatgpt.com"; to != ""; hops++ {
		to = f.get(t, to).Header().Get("Location")
	}

	require.Equal(t, 3, hops)

	f.get(t, "/finnes-ikke?utm_source=chatgpt.com")
	f.get(t, "/robots.txt?utm_source=chatgpt.com")
	f.get(t, "/img/v1/x.jpg?utm_source=chatgpt.com")

	n, err := strconv.Atoi(before)
	require.NoError(t, err)
	require.Equal(t, strconv.Itoa(n+1), count())
}

// llms.txt links every page the sitemap lists and no other, each once: drafts,
// unpublished events and the admin are in neither.
func TestLLMsTxtListsTheSitemap(t *testing.T) {
	f := withMarkets(t)

	gone := f.publish(t, site.Event{Title: "Avpublisert", Start: date("2026-12-05")})
	_, err := f.store.Unpublish(t.Context(), gone.ID, gone.Version)
	require.NoError(t, err)

	rec := f.get(t, "/llms.txt")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "text/plain; charset=utf-8", rec.Header().Get("Content-Type"))

	body := rec.Body.String()
	require.True(t, strings.HasPrefix(body, "# Aspargesgården\n"))

	matches := regexp.MustCompile(`\]\((https://[^)]*)\)`).FindAllStringSubmatch(body, -1)
	links := make([]string, len(matches))
	for i, m := range matches {
		links[i] = m[1]
	}

	urls := f.sitemap(t).URLs
	locs := make([]string, len(urls))
	for i, u := range urls {
		locs[i] = u.Loc
	}

	require.Equal(t, locs, links)

	require.Contains(t, body, "## Kommende arrangementer\n\n- [Julemarked](https://aspargesgaarden.no/arrangementer/2026/julemarked): 14.–15. november 2026\n")
	require.Contains(t, body, "## Tidligere arrangementer\n\n- [Julemarked](https://aspargesgaarden.no/arrangementer/2025/julemarked): 15.–16. november 2025\n")

	for _, hidden := range []string{"Kladd", "Avpublisert", "/admin"} {
		require.NotContains(t, body, hidden)
	}
}
