package server

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/chasefleming/elem-go"
	kraseo "github.com/kradalby/kra/seo"

	"github.com/kradalby/asparges/pages"
	"github.com/kradalby/asparges/seo"
	"github.com/kradalby/asparges/site"
	"github.com/kradalby/asparges/ui"
)

// seoRoutes adds the files crawlers read besides the pages. robots.txt
// welcomes every crawler, the AI ones too: the venue wants to be found by
// people asking assistants. The beta site (NoIndex) shuts them all out.
func (s *Server) seoRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, _ *http.Request) {
		text(w, "text/plain; charset=utf-8", []byte(kraseo.Robots(s.cfg.BaseURL, s.cfg.NoIndex, "/admin")))
	})
	mux.HandleFunc("GET /sitemap.xml", s.sitemap)
	mux.HandleFunc("GET /llms.txt", s.llms)

	if key := s.cfg.IndexNowKey; key != "" {
		mux.HandleFunc("GET /"+key+".txt", func(w http.ResponseWriter, _ *http.Request) {
			text(w, "text/plain; charset=utf-8", []byte(key))
		})
	}
}

func (s *Server) newIndexNow() *seo.IndexNow {
	if s.cfg.IndexNowEndpoint == "" || s.cfg.IndexNowKey == "" {
		return nil
	}

	n, err := seo.NewIndexNow(seo.IndexNowConfig{
		Endpoint: s.cfg.IndexNowEndpoint,
		Key:      s.cfg.IndexNowKey,
		BaseURL:  s.cfg.BaseURL,
		Pages: func(ctx context.Context) ([]kraseo.Page, error) {
			list, err := s.indexable(ctx)
			return list.All(), err
		},
		Log: s.cfg.Log,
	})
	if err != nil {
		s.cfg.Log.Error("indexnow off", "err", err)
		return nil
	}

	return n
}

// Run does the server's background work until ctx ends: telling search
// engines about changed pages, when that is on.
func (s *Server) Run(ctx context.Context) error {
	if s.indexNow == nil {
		<-ctx.Done()
		return nil
	}

	var wg sync.WaitGroup
	defer wg.Wait()

	wg.Go(func() { s.notifyAtMidnight(ctx) })

	return s.indexNow.Run(ctx)
}

// notifyAtMidnight tells IndexNow at each Oslo midnight: an event that
// ended moves its page and the list (lastMod) with no write to call Changed.
func (s *Server) notifyAtMidnight(ctx context.Context) {
	day := site.Today(s.cfg.Now())

	for {
		next := day.AddDays(1)
		midnight := time.Date(next.Year, next.Month, next.Day, 0, 0, 0, 0, site.Oslo)

		select {
		case <-ctx.Done():
			return
		case <-time.After(midnight.Sub(s.cfg.Now())):
		}

		// A timer may wake before the clock reads midnight; then it waits again.
		if today := site.Today(s.cfg.Now()); today != day {
			day = today
			s.indexNow.Notify()
		}
	}
}

func text(w http.ResponseWriter, ctype string, body []byte) {
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(body)
}

// serveKept answers with what build makes, kept with the pages under key,
// its path: it is made from the same data on the same day, so the same
// Invalidate and midnight drop it.
func (s *Server) serveKept(w http.ResponseWriter, r *http.Request, key, ctype string, build func(context.Context) ([]byte, error)) {
	p, err := s.kept(key).Get(r.Context(), key, func(ctx context.Context) (*elem.Element, error) {
		b, err := build(ctx)
		return elem.Fragment(elem.Raw(string(b))), err
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}

	text(w, ctype, p.HTML())
}

func (s *Server) sitemap(w http.ResponseWriter, r *http.Request) {
	s.serveKept(w, r, "/sitemap.xml", "application/xml; charset=utf-8", func(ctx context.Context) ([]byte, error) {
		list, err := s.indexable(ctx)
		if err != nil {
			return nil, err
		}

		return kraseo.Sitemap(s.cfg.BaseURL, list.All())
	})
}

func (s *Server) llms(w http.ResponseWriter, r *http.Request) {
	s.serveKept(w, r, "/llms.txt", "text/plain; charset=utf-8", func(ctx context.Context) ([]byte, error) {
		list, err := s.indexable(ctx)
		if err != nil {
			return nil, err
		}

		return []byte(seo.LLMs(s.cfg.BaseURL, list, s.base().Calendar)), nil
	})
}

// indexable lists every page search engines should know, as routing
// answers them: the fixed pages, the event list and the gallery as the
// menu reads, and every published event, past ones too (they keep their
// page).
func (s *Server) indexable(ctx context.Context) (seo.Pages, error) {
	events, err := s.cfg.Store.PublishedEvents(ctx)
	if err != nil {
		return seo.Pages{}, fmt.Errorf("indexable events: %w", err)
	}

	gallery, err := s.cfg.Store.GalleryUpdatedAt(ctx)
	if err != nil {
		return seo.Pages{}, err
	}

	latest, err := s.cfg.Store.EventListChangedAt(ctx)
	if err != nil {
		return seo.Pages{}, err
	}

	now := s.cfg.Now()
	for _, e := range events {
		latest = later(latest, lastMod(e, now))
	}

	var out seo.Pages
	for _, p := range slices.Sorted(maps.Keys(pages.Fixed)) {
		out.Site = append(out.Site, kraseo.Page{Path: p, Title: pages.Words[p].Title})
	}

	out.Site = append(out.Site,
		kraseo.Page{Path: "/arrangementer", Title: pages.Words["/arrangementer"].Title, LastMod: latest},
		kraseo.Page{Path: "/galleri", Title: pages.Words["/galleri"].Title, LastMod: gallery})

	// llms.txt reads them in the menu's order; the front page, in no menu, first.
	menu := pages.Menu()
	slices.SortStableFunc(out.Site, func(a, b kraseo.Page) int {
		return cmp.Compare(
			slices.IndexFunc(menu, func(m ui.MenuItem) bool { return m.Href == a.Path }),
			slices.IndexFunc(menu, func(m ui.MenuItem) bool { return m.Href == b.Path }))
	})

	upcoming, past := site.Split(events, now)
	for _, e := range upcoming {
		out.Upcoming = append(out.Upcoming, seo.EventPage(e, lastMod(e, now)))
	}

	for _, e := range past {
		out.Past = append(out.Past, seo.EventPage(e, lastMod(e, now)))
	}

	return out, nil
}

// lastMod is the last change to anything an event page shows: an edit of
// the event or one of its photos (alt text, crop, credit), or the Oslo
// midnight it ended, which moved it to the past and took its ticket link.
func lastMod(e site.Event, now time.Time) time.Time {
	t := e.UpdatedAt
	for _, p := range e.Photos() {
		t = later(t, p.UpdatedAt)
	}

	if e.IsOver(now) {
		d := e.LastDay().AddDays(1)
		t = later(t, time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, site.Oslo))
	}

	return t
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}

	return a
}
