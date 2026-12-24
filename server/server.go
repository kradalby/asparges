// Package server routes HTTP requests for asparges.
package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/chasefleming/elem-go"
	"github.com/kradalby/kra/render"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/kradalby/asparges/booking"
	"github.com/kradalby/asparges/pages"
	"github.com/kradalby/asparges/seo"
	"github.com/kradalby/asparges/site"
	"github.com/kradalby/asparges/static"
	"github.com/kradalby/asparges/ui"
)

// redirects maps every old address to its new one, permanently. Old links
// and search results must keep working, so rows are never removed.
var redirects = map[string]string{
	"/facilities":     "/lokaler",
	"/about":          "/om-oss",
	"/contact":        "/kontakt",
	"/events":         "/arrangementer",
	"/christmas":      "/julemarked",
	"/christmas/2026": "/arrangementer/2026/julemarked",
	"/gallery":        "/galleri",
}

// evergreen addresses lead to the newest published event with a slug. The
// redirect is temporary: next year it points elsewhere.
var evergreen = map[string]string{
	"/julemarked": "julemarked",
}

// Config is what the public site is built from.
type Config struct {
	// BaseURL is the public origin, without a trailing slash.
	BaseURL string
	// Dev runs without tsnet: the public handler also serves metrics and the
	// admin, signed in as tsauth's dev user; see Public.
	Dev    bool
	Store  *site.Store
	Images Images
	// Now is the clock that decides upcoming and past.
	Now func() time.Time
	Log *slog.Logger
	// NoIndex keeps the site out of search engines (the beta site): every
	// response says noindex and robots.txt shuts crawlers out.
	NoIndex bool
	// IndexNowKey is served at /<key>.txt; empty serves none.
	IndexNowKey string
	// IndexNowEndpoint receives the addresses Changed affects; empty sends
	// nothing (--dev, --noindex, tests).
	IndexNowEndpoint string
	// Admin is what Admin needs; see AdminConfig.
	Admin AdminConfig
	// UmamiSiteID is the site's id on the Umami server; empty puts no
	// tracker on the pages and leaves Umami out of the CSP.
	UmamiSiteID string
	// Calendar is the booking calendar the contact page shows; nil shows
	// none.
	Calendar *booking.Feed
}

// Images is the photo store (images.Store) as the server uses it.
type Images interface {
	// Handler serves the variants under /img/.
	Handler() http.Handler
	// Enqueue tells it a photo was added, recropped, published or deleted,
	// so its files are built or removed.
	Enqueue(sha256 string)
}

// Server answers the public site, keeping rendered pages until a change.
type Server struct {
	cfg   Config
	pages *render.Store
	// calendarPages keeps what shows the booking calendar (calendarPaths),
	// which the calendar drops on its own beat (CalendarChanged).
	calendarPages *render.Store
	indexNow      *seo.IndexNow // nil when off
	// umami is fixed at start: kept pages and the CSP header must agree.
	umami ui.Umami
	csp   string
}

// New returns a Server; cfg.Store, cfg.Images and cfg.Now are required.
func New(cfg Config) *Server {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}

	s := &Server{
		cfg:           cfg,
		pages:         render.New(cfg.Now, render.WithLocation(site.Oslo)),
		calendarPages: render.New(cfg.Now, render.WithLocation(site.Oslo)),
	}
	s.indexNow = s.newIndexNow()

	// The tracker reports from the configured host only, so the beta site
	// can have a site of its own and a copy elsewhere stays silent.
	if cfg.UmamiSiteID != "" {
		host := cfg.BaseURL
		if u, err := url.Parse(cfg.BaseURL); err == nil {
			host = u.Hostname()
		}

		s.umami = ui.Umami{SiteID: cfg.UmamiSiteID, Domain: host}
	}

	s.csp = ui.CSP(s.umami)

	return s
}

// Changed is the one call every admin write makes once it has committed:
// events, photos, crops, photographers, the gallery. It names the photos
// that were uploaded, recropped, published or deleted, so the photo store
// builds or removes their files; every kept page is dropped and renders
// afresh on its next request. Search engines hear of the pages that
// changed.
func (s *Server) Changed(photos ...string) {
	// Pages first: the worker removes an old crop's files, which a kept
	// page still links.
	s.pages.Invalidate()
	s.calendarPages.Invalidate()

	for _, sha := range photos {
		s.cfg.Images.Enqueue(sha)
	}

	if s.indexNow != nil {
		s.indexNow.Notify()
	}
}

// calendarPaths are the addresses that show the booking calendar.
var calendarPaths = map[string]bool{"/kontakt": true, "/llms.txt": true}

// CalendarChanged drops the kept pages that show the booking calendar,
// and only those: the calendar calls it on every read while it is shown,
// so a kept page's time left is never older than one read.
func (s *Server) CalendarChanged() { s.calendarPages.Invalidate() }

// kept is the store that keeps the page at path.
func (s *Server) kept(path string) *render.Store {
	if calendarPaths[path] {
		return s.calendarPages
	}

	return s.pages
}

// Public returns the handler for the local listener. In production nginx
// exposes that listener to the internet, so it must only carry public pages;
// metrics, debug and admin belong on the tsnet listener.
func (s *Server) Public() (http.Handler, error) {
	mux := http.NewServeMux()
	mux.Handle("GET "+static.Prefix, static.Assets.Handler())

	mux.Handle("GET /img/", s.cfg.Images.Handler())
	s.seoRoutes(mux)
	mux.HandleFunc("GET /", s.route)

	// --dev runs without tsnet, so its loopback-only listener stands in for
	// the tailnet one to keep metrics and the admin reachable during local
	// work.
	var admin http.Handler
	if s.cfg.Dev {
		mux.Handle("GET /metrics", promhttp.Handler())

		var err error
		if admin, err = s.Admin(); err != nil {
			return nil, err
		}
	}

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Every method, beside the pages' GET /: the mux cannot hold both.
		if admin != nil && strings.HasPrefix(r.URL.Path, "/admin/") {
			admin.ServeHTTP(w, r)
			return
		}

		seo.CountBot(r)
		mux.ServeHTTP(w, r)
	})

	return promhttp.InstrumentHandlerDuration(metricRequestSeconds,
		promhttp.InstrumentHandlerCounter(metricRequests, h)), nil
}

// LocalHeaders wraps all the local listener sends, the router's own answers
// included, in the public site's headers; in --dev the admin under /admin/
// gets its own, as on the tailnet listener.
func (s *Server) LocalHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.Dev && strings.HasPrefix(r.URL.Path, "/admin/") {
			s.adminHeaders(w.Header())
		} else {
			h := w.Header()
			h.Set("Content-Security-Policy", s.csp)
			h.Set("X-Content-Type-Options", "nosniff")
			s.noIndex(h)
		}

		next.ServeHTTP(w, r)
	})
}

// TailnetHeaders wraps all the tailnet listener sends in the admin's
// headers: it is the admin's origin, and its files and refusals are too.
// The ops pages under /debug/ get a policy of their own.
func (s *Server) TailnetHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.adminHeaders(w.Header())

		if strings.HasPrefix(r.URL.Path, "/debug/") {
			w.Header().Set("Content-Security-Policy", ui.DebugCSP())
		}

		next.ServeHTTP(w, r)
	})
}

func (s *Server) adminHeaders(h http.Header) {
	h.Set("Content-Security-Policy", ui.AdminCSP())
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	s.noIndex(h)
}

func (s *Server) noIndex(h http.Header) {
	if s.cfg.NoIndex {
		h.Set("X-Robots-Tag", "noindex")
	}
}

// answer is how the site answers an address: a page kept under it, or a
// redirect.
type answer struct {
	build render.Builder
	to    string
	code  int
}

func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	ctx, path := r.Context(), r.URL.Path

	a, ok, err := s.lookup(ctx, path)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	// An address with a trailing slash, or a folder's index.html as the old
	// host served it, goes in one hop wherever the bare address does, but
	// only if that exists: anything else is a plain 404.
	bare := strings.TrimRight(path, "/")
	if dir, index := strings.CutSuffix(path, "/index.html"); index {
		bare = cmp.Or(dir, "/")
	}

	if !ok && bare != path && bare != "" {
		a, ok, err = s.lookup(ctx, bare)
		if err != nil {
			s.fail(w, r, err)
			return
		}

		if ok && a.build != nil {
			a = answer{to: bare, code: http.StatusMovedPermanently, build: a.build}
		}
	}

	switch {
	case !ok:
		s.notFound(w, r)
	case a.to == "":
		s.servePage(w, r, path, a.build)
	default:
		// A page behind a slash redirect must exist before we point at it.
		if a.build != nil {
			if _, err := s.kept(a.to).Get(ctx, a.to, a.build); err != nil {
				s.pageErr(w, r, err)
				return
			}
		}

		to := a.to
		if r.URL.RawQuery != "" {
			to += "?" + r.URL.RawQuery
		}

		// The path is one of ours (a known address or an event's); only the
		// query comes from the request, and it cannot change the host.
		http.Redirect(w, r, to, a.code) //nolint:gosec // see above
	}
}

// lookup finds the answer for path; ok is false for an unknown address.
func (s *Server) lookup(ctx context.Context, path string) (a answer, ok bool, err error) {
	if page, fixed := pages.Fixed[path]; fixed {
		return answer{build: func(ctx context.Context) (*elem.Element, error) {
			st, err := s.site(ctx)
			return page(st), err
		}}, true, nil
	}

	switch path {
	case "/arrangementer":
		return answer{build: s.eventList}, true, nil
	case "/galleri":
		return answer{build: s.gallery}, true, nil
	}

	if year, slug, isEvent := eventAddress(path); isEvent {
		return answer{build: s.eventPage(year, slug)}, true, nil
	}

	if to, old := redirects[path]; old {
		return answer{to: to, code: http.StatusMovedPermanently}, true, nil
	}

	if slug, ever := evergreen[path]; ever {
		e, err := s.cfg.Store.NewestPublishedEvent(ctx, slug)
		switch {
		case errors.Is(err, site.ErrNotFound):
			return answer{}, false, nil
		case err != nil:
			return answer{}, false, err
		}

		return answer{to: e.Path(), code: http.StatusFound}, true, nil
	}

	return answer{}, false, nil
}

// eventAddress parses /arrangementer/{year}/{slug}. Only the canonical
// spelling counts, so one page is never kept under two keys.
func eventAddress(path string) (year int, slug string, ok bool) {
	rest, ok := strings.CutPrefix(path, "/arrangementer/")
	if !ok {
		return 0, "", false
	}

	y, slug, ok := strings.Cut(rest, "/")
	if !ok || slug == "" || strings.Contains(slug, "/") {
		return 0, "", false
	}

	year, err := strconv.Atoi(y)
	if err != nil || strconv.Itoa(year) != y || year < 1 {
		return 0, "", false
	}

	return year, slug, true
}

func (s *Server) eventList(ctx context.Context) (*elem.Element, error) {
	st, err := s.site(ctx)
	if err != nil {
		return nil, err
	}

	events, err := s.cfg.Store.PublishedEvents(ctx)
	if err != nil {
		return nil, fmt.Errorf("event list: %w", err)
	}

	return pages.Events(st, events, s.cfg.Now()), nil
}

func (s *Server) eventPage(year int, slug string) render.Builder {
	return func(ctx context.Context) (*elem.Element, error) {
		e, err := s.cfg.Store.PublishedEvent(ctx, year, slug)
		if err != nil {
			return nil, err
		}

		st, err := s.site(ctx)
		if err != nil {
			return nil, err
		}

		return pages.Event(st, e, s.cfg.Now()), nil
	}
}

func (s *Server) gallery(ctx context.Context) (*elem.Element, error) {
	st, err := s.site(ctx)
	if err != nil {
		return nil, err
	}

	photos, err := s.cfg.Store.Gallery(ctx)
	if err != nil {
		return nil, fmt.Errorf("gallery: %w", err)
	}

	return pages.Galleri(st, photos), nil
}

// site is what pages need, with today's menu.
func (s *Server) site(ctx context.Context) (pages.Site, error) {
	st := s.base()

	entries, err := s.cfg.Store.Menu(ctx)
	if err != nil {
		return st, fmt.Errorf("menu: %w", err)
	}

	st.Menu = pages.Menu(entries...)

	return st, nil
}

// base is site without the events' menu entries, which need the database.
func (s *Server) base() pages.Site {
	st := pages.Site{BaseURL: s.cfg.BaseURL, Menu: pages.Menu(), Umami: s.umami, NoIndex: s.cfg.NoIndex}
	if s.cfg.Calendar != nil {
		st.Calendar = booking.Calendar{Unavailable: true}
		if days, read, ok := s.cfg.Calendar.Shown(); ok {
			st.Calendar = booking.NewCalendar(days, read, s.cfg.Now())
		}
	}

	return st
}

func (s *Server) servePage(w http.ResponseWriter, r *http.Request, key string, build render.Builder) {
	p, err := s.kept(key).Get(r.Context(), key, build)
	if err != nil {
		s.pageErr(w, r, err)
		return
	}

	seo.CountReferral(r)
	p.ServeHTTP(w, r)
}

func (s *Server) pageErr(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, site.ErrNotFound) {
		s.notFound(w, r)
		return
	}

	s.fail(w, r, err)
}

// notFoundKey keeps one 404 page for every unknown address, which are
// endless; no path is without its leading slash.
const notFoundKey = "404"

// notFound sends the kept 404 page as it is: no ETag, so a 304 can never
// stand in for it.
func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	var body []byte

	p, err := s.pages.Get(r.Context(), notFoundKey, func(ctx context.Context) (*elem.Element, error) {
		st, err := s.site(ctx)
		if err != nil {
			return nil, err
		}

		return pages.NotFound(st), nil
	})
	if err != nil {
		// Without the events' menu entries, the visitor still gets the page.
		s.cfg.Log.ErrorContext(r.Context(), "rendering 404", "err", err)
		body = []byte(pages.NotFound(s.base()).Render())
	} else {
		body = p.HTML()
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write(body)
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	s.cfg.Log.ErrorContext(r.Context(), "serving page", "path", r.URL.Path, "err", err)
	http.Error(w, "Noe gikk galt. Prøv igjen om litt.", http.StatusInternalServerError)
}

// Public requests as the service answered them, for the dashboard's error
// and latency graphs.
var (
	metricRequests = register(prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "asparges_http_requests_total",
		Help: "Public requests answered, by status code.",
	}, []string{"code"}))
	metricRequestSeconds = register(prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "asparges_http_request_duration_seconds",
		Help:    "Time to answer a public request.",
		Buckets: prometheus.DefBuckets,
	}, nil))
)

// register adds c to the default registry, which the service serves on
// /metrics, as the images package does.
func register[C prometheus.Collector](c C) C {
	prometheus.MustRegister(c)
	return c
}
