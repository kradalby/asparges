package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"

	"github.com/kradalby/asparges/images"
	"github.com/kradalby/asparges/pages"
	"github.com/kradalby/asparges/site"
	"github.com/kradalby/asparges/ui"
)

// The callers the admin tests make requests as.
const (
	kristine  = "100.64.0.1:41000" // admin user with the grant
	anders    = "100.64.0.2:41000" // tailnet user without it
	monitor   = "100.64.0.3:41000" // tagged monitoring node
	stranger  = "100.64.0.9:41000" // WhoIs knows nobody here
	adminHost = "asparges.tail1234.ts.net"
)

// fakeTailnet answers WhoIs and the node's own names as tsnet would. A nil
// entry in who is the local API's JSON null; statusErr and noSelf are a
// node that cannot say who it is.
type fakeTailnet struct {
	who       map[string]*apitype.WhoIsResponse
	statusErr error
	noSelf    bool
}

func (f *fakeTailnet) WhoIs(_ context.Context, addr string) (*apitype.WhoIsResponse, error) {
	w, ok := f.who[addr]
	if !ok {
		return nil, errors.New("no peer with that address")
	}

	return w, nil
}

func (f *fakeTailnet) StatusWithoutPeers(context.Context) (*ipnstate.Status, error) {
	if f.statusErr != nil {
		return nil, f.statusErr
	}

	if f.noSelf {
		return &ipnstate.Status{}, nil
	}

	return &ipnstate.Status{
		Self:         &ipnstate.PeerStatus{DNSName: adminHost + "."},
		TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.100"), netip.MustParseAddr("fd7a:115c:a1e0::100")},
	}, nil
}

func peer(login, display string, caps ...string) *apitype.WhoIsResponse {
	w := &apitype.WhoIsResponse{
		Node:        &tailcfg.Node{ComputedName: strings.Split(login, "@")[0] + "-laptop"},
		UserProfile: &tailcfg.UserProfile{LoginName: login, DisplayName: display},
		CapMap:      tailcfg.PeerCapMap{},
	}
	for _, c := range caps {
		w.CapMap[CapName] = append(w.CapMap[CapName], tailcfg.RawMessage(c))
	}

	return w
}

func newFakeTailnet() *fakeTailnet {
	return &fakeTailnet{who: map[string]*apitype.WhoIsResponse{
		kristine: peer("kristine@example.com", "Kristine", `{"admin":true}`),
		anders:   peer("anders@example.com", "Anders"),
		monitor:  peer("tagged-devices", ""),
	}}
}

// fakePhotos stands in for images.Store where the tests need no vips.
type fakePhotos struct {
	mu      sync.Mutex
	status  map[string]images.Status
	asked   int // Status calls
	retried []string
}

func (f *fakePhotos) Intake(_ context.Context, r io.Reader, record func(images.Original) error) (images.Original, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return images.Original{}, err
	}

	sum := sha256.Sum256(b)
	o := images.Original{SHA256: hex.EncodeToString(sum[:]), MIME: "image/jpeg", Width: 1600, Height: 1200}

	return o, record(o)
}

func (f *fakePhotos) Status(p images.Photo) images.Status {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.asked++

	if st, ok := f.status[p.SHA256]; ok {
		return st
	}

	return images.Status{State: images.StateReady, Ready: 40, Total: 40, Preview: "/img/x"}
}

func (f *fakePhotos) Enqueue(sha string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.retried = append(f.retried, sha)
	delete(f.status, sha)
}

type adminFixture struct {
	*fixture

	admin  http.Handler
	photos *fakePhotos
	logs   *bytes.Buffer
}

// newAdmin is the admin over a temp database, as the tsnet listener has it,
// or in --dev as the local listener does. Its photo store is a fake; see
// withVips for the real one.
func newAdmin(t *testing.T, dev bool) *adminFixture {
	t.Helper()

	f := newFixture(t, dev)
	fp := &fakePhotos{status: map[string]images.Status{}}

	logs := &bytes.Buffer{}
	f.srv.cfg.Log = slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	f.srv.cfg.Admin = AdminConfig{Tailnet: newFakeTailnet(), Photos: fp}

	if dev {
		f.srv.cfg.Admin.Tailnet = nil
		f.h = must(f.srv.Public())

		return &adminFixture{fixture: f, admin: f.h, photos: fp, logs: logs}
	}

	return &adminFixture{fixture: f, admin: must(f.srv.Admin()), photos: fp, logs: logs}
}

type req struct {
	from    string // RemoteAddr; kristine when empty
	host    string // adminHost when empty
	local   string // the listener's address; tsnet's, or in --dev loopback, when empty
	body    any    // JSON-encoded unless a string or []byte
	ctype   string // application/json when a body is given
	headers map[string]string
}

func (a *adminFixture) do(t *testing.T, method, path string, r req) *httptest.ResponseRecorder {
	t.Helper()

	var body io.Reader

	switch b := r.body.(type) {
	case nil:
	case string:
		body = strings.NewReader(b)
	case []byte:
		body = bytes.NewReader(b)
	default:
		j, err := json.Marshal(b)
		require.NoError(t, err)

		body = bytes.NewReader(j)
	}

	local := cmpOr(r.local, "100.64.0.100:80")
	if a.srv.cfg.Dev {
		local = cmpOr(r.local, "127.0.0.1:8090")
	}

	ctx := context.WithValue(t.Context(), http.LocalAddrContextKey, net.TCPAddrFromAddrPort(netip.MustParseAddrPort(local)))
	rq := httptest.NewRequestWithContext(ctx, method, path, body)
	rq.RemoteAddr = cmpOr(r.from, kristine)
	rq.Host = cmpOr(r.host, adminHost)

	if body != nil {
		rq.Header.Set("Content-Type", cmpOr(r.ctype, "application/json"))
	}

	for k, v := range r.headers {
		rq.Header.Set(k, v)
	}

	listener := a.srv.TailnetHeaders
	if a.srv.cfg.Dev {
		listener = a.srv.LocalHeaders
	}

	rec := httptest.NewRecorder()
	listener(a.admin).ServeHTTP(rec, rq)

	return rec
}

func cmpOr(s, def string) string {
	if s == "" {
		return def
	}

	return s
}

// errorsOf decodes an error body.
func errorsOf(t *testing.T, rec *httptest.ResponseRecorder) []problem {
	t.Helper()

	var b struct {
		Errors []problem `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &b), rec.Body.String())

	return b.Errors
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()

	var v T
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &v), rec.Body.String())

	return v
}

// routes is every admin address, with a body each would accept.
var routes = []struct{ method, path string }{
	{"GET", "/admin/"},
	{"GET", "/admin/arrangementer/4"},
	{"GET", "/admin/api/me"},
	{"GET", "/admin/api/events"},
	{"POST", "/admin/api/events"},
	{"GET", "/admin/api/events/1"},
	{"PUT", "/admin/api/events/1"},
	{"POST", "/admin/api/events/1/publish"},
	{"POST", "/admin/api/events/1/unpublish"},
	{"POST", "/admin/api/events/1/copy"},
	{"DELETE", "/admin/api/events/1"},
	{"POST", "/admin/api/preview"},
	{"POST", "/admin/api/photos"},
	{"GET", "/admin/api/photos/status?ids=1"},
	{"GET", "/admin/api/photos/1"},
	{"PUT", "/admin/api/photos/1"},
	{"PUT", "/admin/api/photos/1/crops"},
	{"POST", "/admin/api/photos/1/prepare"},
	{"DELETE", "/admin/api/photos/1"},
	{"GET", "/admin/api/photographers"},
	{"POST", "/admin/api/photographers"},
	{"PUT", "/admin/api/photographers/1"},
	{"GET", "/admin/api/gallery"},
	{"PUT", "/admin/api/gallery"},
}

// Reaching the node is not enough: only the grant lets anyone in, on every
// route, and the refusal says nothing about what is behind it.
func TestAdminAccess(t *testing.T) {
	callers := []struct {
		name    string
		from    string
		host    string
		allowed bool
	}{
		{"admin user", kristine, "", true},
		{"admin user by short name", kristine, "asparges", true},
		{"admin user by address", kristine, "100.64.0.100:80", true},
		// What a browser sends for http://[fd7a:115c:a1e0::100]/admin/.
		{"admin user by IPv6 address", kristine, "[fd7a:115c:a1e0::100]", true},
		{"admin user by IPv6 address and port", kristine, "[fd7a:115c:a1e0::100]:80", true},
		{"tailnet user without the grant", anders, "", false},
		{"monitoring node", monitor, "", false},
		{"no identity", stranger, "", false},
		// A page elsewhere whose DNS name was rebound to this node's address.
		{"admin user, foreign host", kristine, "asparges.evil.example", false},
	}

	for _, c := range callers {
		for _, rt := range routes {
			t.Run(c.name+" "+rt.method+" "+rt.path, func(t *testing.T) {
				a := newAdmin(t, false)
				rec := a.do(t, rt.method, rt.path, req{from: c.from, host: c.host, body: "{}"})

				if c.allowed {
					require.NotEqual(t, http.StatusForbidden, rec.Code, rec.Body.String())
					return
				}

				require.Equal(t, http.StatusForbidden, rec.Code)
				require.NotContains(t, rec.Body.String(), "Kristine")
				if strings.HasPrefix(rt.path, "/admin/api/") {
					require.Len(t, errorsOf(t, rec), 1)
				}
			})
		}
	}
}

// Whatever the tailnet cannot tell, the answer is no, never a crash or a way
// in: the node's own names unknown, a caller WhoIs knows nothing of, or no
// tailnet at all outside --dev, which refuses to start.
func TestAdminAccessWhenTheTailnetCannotTell(t *testing.T) {
	tests := []struct {
		name    string
		breakIt func(*adminFixture, *fakeTailnet)
	}{
		{"status fails", func(_ *adminFixture, tn *fakeTailnet) { tn.statusErr = errors.New("tailscaled is not running") }},
		{"no self", func(_ *adminFixture, tn *fakeTailnet) { tn.noSelf = true }},
		{"WhoIs answers null", func(_ *adminFixture, tn *fakeTailnet) { tn.who[kristine] = nil }},
		{"no user profile", func(_ *adminFixture, tn *fakeTailnet) { tn.who[kristine].UserProfile = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAdmin(t, false)
			tn := newFakeTailnet()
			a.srv.cfg.Admin.Tailnet = tn
			tt.breakIt(a, tn)
			a.admin = must(a.srv.Admin())

			rec := a.do(t, "GET", "/admin/api/me", req{})
			require.Equal(t, http.StatusForbidden, rec.Code)
			require.Equal(t, []problem{{Code: "forbidden"}}, errorsOf(t, rec))
		})
	}

	a := newAdmin(t, false)
	a.srv.cfg.Admin.Tailnet = nil
	_, err := a.srv.Admin()
	require.Error(t, err)

	var none *fakeTailnet
	a.srv.cfg.Admin.Tailnet = none
	_, err = a.srv.Admin()
	require.Error(t, err, "a nil client, as tsnet gives when it cannot start")
}

// Only {"admin": true} opens the admin, not the value kra's ops grant gives
// Prometheus. A malformed value is no, but spoils no other.
func TestAdminCapabilityShape(t *testing.T) {
	tests := []struct {
		name string
		caps []string
		want bool
	}{
		{"admin", []string{`{"admin":true}`}, true},
		{"one of several", []string{`{"admin":false}`, `{"admin":true}`}, true},
		{"false", []string{`{"admin":false}`}, false},
		{"empty", []string{`{}`}, false},
		{"metrics", []string{`{"metrics":true}`}, false},
		{"malformed", []string{`"admin"`}, false},
		{"malformed beside admin", []string{`"admin"`, `{"admin":true}`}, true},
		{"none", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAdmin(t, false)
			a.srv.cfg.Admin.Tailnet.(*fakeTailnet).who[kristine] = peer("kristine@example.com", "Kristine", tt.caps...) //nolint:forcetypeassert // newAdmin's fake

			rec := a.do(t, "GET", "/admin/api/me", req{})
			require.Equal(t, tt.want, rec.Code == http.StatusOK, rec.Body.String())
		})
	}
}

func TestAdminMe(t *testing.T) {
	a := newAdmin(t, false)
	got := decode[map[string]string](t, a.do(t, "GET", "/admin/api/me", req{}))
	require.Equal(t, map[string]string{"name": "Kristine", "siteUrl": "https://aspargesgaarden.no"}, got)

	noDisplay := newAdmin(t, false)
	noDisplay.srv.cfg.Admin.Tailnet.(*fakeTailnet).who[kristine].UserProfile.DisplayName = ""
	got = decode[map[string]string](t, noDisplay.do(t, "GET", "/admin/api/me", req{}))
	require.Equal(t, "kristine@example.com", got["name"])
}

// --dev has no tailnet: the loopback listener carries the admin, and every
// caller is the developer, as long as the browser came by a loopback name.
func TestAdminDev(t *testing.T) {
	a := newAdmin(t, true)

	got := decode[map[string]string](t, a.do(t, "GET", "/admin/api/me", req{from: "127.0.0.1:5000", host: "127.0.0.1:8090"}))
	require.Equal(t, DevName, got["name"])

	rec := a.do(t, "GET", "/admin/api/me", req{from: "127.0.0.1:5000", host: "localhost:8090"})
	require.Equal(t, http.StatusOK, rec.Code)

	rec = a.do(t, "GET", "/admin/api/me", req{from: "127.0.0.1:5000", host: "rebound.example:8090"})
	require.Equal(t, http.StatusForbidden, rec.Code)

	// The Host is the caller's to send: the listener must be loopback too.
	rec = a.do(t, "GET", "/admin/api/me", req{from: "192.168.1.5:5000", host: "127.0.0.1:8090", local: "192.168.1.2:8090"})
	require.Equal(t, http.StatusForbidden, rec.Code)

	// The public pages are still there beside it.
	require.Equal(t, http.StatusOK, a.get(t, "/").Code)
}

// The admin is cookie-less, but a page elsewhere can still make a browser on
// the tailnet send a request: writes must come from the admin's own origin.
func TestAdminCrossOriginWrites(t *testing.T) {
	tests := []struct {
		name    string
		headers map[string]string
		ctype   string
		want    int
		code    string
	}{
		{"same origin", map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "https://" + adminHost}, "", http.StatusCreated, ""},
		{"no browser headers (curl)", nil, "", http.StatusCreated, ""},
		{"cross site", map[string]string{"Sec-Fetch-Site": "cross-site"}, "", http.StatusForbidden, "cross_origin"},
		{"same site, other host", map[string]string{"Sec-Fetch-Site": "same-site"}, "", http.StatusForbidden, "cross_origin"},
		{"foreign origin, old browser", map[string]string{"Origin": "https://evil.example"}, "", http.StatusForbidden, "cross_origin"},
		{"form post", nil, "application/x-www-form-urlencoded", http.StatusBadRequest, "bad_request"},
		{"text post", nil, "text/plain", http.StatusBadRequest, "bad_request"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAdmin(t, false)
			rec := a.do(t, "POST", "/admin/api/photographers", req{
				body: map[string]string{"name": "Ola"}, ctype: tt.ctype, headers: tt.headers,
			})
			require.Equal(t, tt.want, rec.Code, rec.Body.String())

			if tt.code != "" {
				require.Equal(t, []problem{{Code: tt.code}}, errorsOf(t, rec))
			}
		})
	}

	// Reads stay possible: another site cannot see the answer anyway.
	a := newAdmin(t, false)
	rec := a.do(t, "GET", "/admin/api/me", req{headers: map[string]string{"Sec-Fetch-Site": "cross-site"}})
	require.Equal(t, http.StatusOK, rec.Code)
}

func TestAdminHeaders(t *testing.T) {
	a := newAdmin(t, false)

	// The app's document revalidates instead, so a deploy reaches an open tab.
	for path, cache := range map[string]string{"/admin/": "no-cache", "/admin/api/me": "no-store", "/admin/api/nope": "no-store"} {
		rec := a.do(t, "GET", path, req{})
		h := rec.Header()
		require.Equal(t, ui.AdminCSP(), h.Get("Content-Security-Policy"), path)
		require.Equal(t, cache, h.Get("Cache-Control"), path)
		require.Equal(t, "nosniff", h.Get("X-Content-Type-Options"), path)
	}

	// Only the ops pages may style themselves inline.
	require.Equal(t, ui.DebugCSP(), a.do(t, "GET", "/debug/statsviz/", req{}).Header().Get("Content-Security-Policy"))

	rec := a.do(t, "GET", "/admin/api/nope", req{})
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.Equal(t, []problem{{Code: "not_found"}}, errorsOf(t, rec))
}

// The admin says noindex as every response does on the beta site, and is no
// visit and no crawler request in the site's metrics.
func TestAdminNoIndexAndUncounted(t *testing.T) {
	a := newAdmin(t, true)
	a.srv.cfg.NoIndex = true
	a.h = must(a.srv.Public())
	a.admin = a.h

	counted := func() float64 {
		mfs, err := prometheus.DefaultGatherer.Gather()
		require.NoError(t, err)

		var n float64
		for _, mf := range mfs {
			if mf.GetName() == "asparges_bot_requests_total" || mf.GetName() == "asparges_referrals_total" {
				for _, m := range mf.GetMetric() {
					n += m.GetCounter().GetValue()
				}
			}
		}

		return n
	}

	before := counted()

	for _, path := range []string{"/admin/", "/admin/api/me"} {
		rec := a.do(t, "GET", path+"?utm_source=chatgpt.com", req{
			from: "127.0.0.1:5000", host: "127.0.0.1:8090",
			headers: map[string]string{"User-Agent": "Mozilla/5.0 (compatible; GPTBot/1.1; +https://openai.com/gptbot)"},
		})
		require.Equal(t, http.StatusOK, rec.Code, path)
		require.Equal(t, "noindex", rec.Header().Get("X-Robots-Tag"), path)
	}

	require.InDelta(t, before, counted(), 0)
}

// Every address under /admin/ but the API is the app's document.
func TestAdminApp(t *testing.T) {
	a := newAdmin(t, false)
	want := pages.Admin().Render()

	for _, path := range []string{"/admin/", "/admin/arrangementer/4", "/admin/galleri"} {
		rec := a.do(t, "GET", path, req{})
		require.Equal(t, http.StatusOK, rec.Code, path)
		require.Equal(t, want, rec.Body.String(), path)
	}

	require.Equal(t, http.StatusMethodNotAllowed, a.do(t, "POST", "/admin/", req{}).Code)

	// The API stays the API, and the app is as closed as the rest.
	require.Equal(t, http.StatusOK, a.do(t, "GET", "/admin/api/me", req{}).Code)
	require.Equal(t, http.StatusForbidden, a.do(t, "GET", "/admin/", req{from: anders}).Code)
}

// Every write says who did what.
func TestAdminAudit(t *testing.T) {
	a := newAdmin(t, false)
	rec := a.do(t, "POST", "/admin/api/photographers", req{body: map[string]string{"name": "Ola"}})
	require.Equal(t, http.StatusCreated, rec.Code)

	require.Contains(t, a.logs.String(), `"msg":"admin: photographer saved","user":"kristine@example.com","node":"kristine-laptop"`)

	rec = a.do(t, "GET", "/admin/api/me", req{from: anders})
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Contains(t, a.logs.String(), `"msg":"tsauth: refused","code":"forbidden"`)
}

// writeFixture has a published event and a draft on one photo, an
// unused photo and a photographer, and "/" kept with its ETag. Behind the
// admin's back an event joined the menu, so a dropped "/" shows "Skjult".
type writeFixture struct {
	a                *adminFixture
	main, unused     site.Photo
	published, draft eventJSON
	photographer     site.Photographer
	etag             string
}

func newWriteFixture(t *testing.T) writeFixture {
	t.Helper()

	w := writeFixture{a: newAdmin(t, false)}
	w.main, w.unused = w.a.storedPhoto(t, 'a'), w.a.storedPhoto(t, 'b')

	e := decode[eventJSON](t, w.a.do(t, "POST", "/admin/api/events", req{body: julemarked(w.main)}))
	w.published = decode[eventJSON](t, w.a.do(t, "POST", "/admin/api/events/"+itoa(e.ID)+"/publish", req{body: map[string]any{"version": e.Version}}))
	w.draft = decode[eventJSON](t, w.a.do(t, "POST", "/admin/api/events", req{body: titled(julemarked(w.main), "Adventsmarked")}))

	var err error
	w.main, err = w.a.store.Photo(t.Context(), w.main.ID)
	require.NoError(t, err)

	w.photographer, err = w.a.store.CreatePhotographer(t.Context(), site.Photographer{Name: "Ola"})
	require.NoError(t, err)

	w.etag = w.a.get(t, "/").Header().Get("ETag")
	require.NotEmpty(t, w.etag)

	hidden, err := w.a.store.CreateEvent(t.Context(), site.Event{
		Title: "Skjult", Start: date("2026-12-01"), ShowInMenu: true, MainPhoto: &w.main,
	})
	require.NoError(t, err)
	_, err = w.a.store.Publish(t.Context(), hidden.ID, hidden.Version)
	require.NoError(t, err)

	w.a.images.enqueued = nil

	return w
}

func titled(in map[string]any, title string) map[string]any {
	in["title"] = title
	return in
}

type call struct {
	method, path string
	r            req
}

// Every write route that changes what the public pages show drops the kept
// pages and asks for the photos it needs built; a refused write does neither.
func TestAdminWritesReachThePages(t *testing.T) {
	upload := []byte("a new photo")
	uploadSum := sha256.Sum256(upload)

	tests := []struct {
		route   string // as registered
		ok      func(w writeFixture) call
		refused func(w writeFixture) call
		// enqueued is what a successful write asks to be built.
		enqueued func(w writeFixture) []string
		kept     bool // nothing public changed
	}{
		{
			route: "POST /admin/api/events",
			ok: func(w writeFixture) call {
				return call{"POST", "/admin/api/events", req{body: titled(julemarked(w.main), "Påskemarked")}}
			},
			refused: func(writeFixture) call { return call{"POST", "/admin/api/events", req{body: "{"}} },
		},
		{
			route: "PUT /admin/api/events/{id}",
			ok: func(w writeFixture) call {
				in := julemarked(w.main)
				in["version"], in["slug"] = w.published.Version, w.published.Slug

				return call{"PUT", "/admin/api/events/" + itoa(w.published.ID), req{body: in}}
			},
			refused: func(w writeFixture) call {
				in := julemarked(w.main)
				in["version"] = 999

				return call{"PUT", "/admin/api/events/" + itoa(w.published.ID), req{body: in}}
			},
			enqueued: func(w writeFixture) []string { return []string{w.main.SHA256} },
		},
		{
			route: "POST /admin/api/events/{id}/publish",
			ok: func(w writeFixture) call {
				return call{"POST", "/admin/api/events/" + itoa(w.draft.ID) + "/publish", req{body: map[string]any{"version": w.draft.Version}}}
			},
			refused: func(w writeFixture) call {
				return call{"POST", "/admin/api/events/" + itoa(w.draft.ID) + "/publish", req{body: map[string]any{"version": 0}}}
			},
			enqueued: func(w writeFixture) []string { return []string{w.main.SHA256} },
		},
		{
			route: "POST /admin/api/events/{id}/unpublish",
			ok: func(w writeFixture) call {
				return call{"POST", "/admin/api/events/" + itoa(w.published.ID) + "/unpublish", req{body: map[string]any{"version": w.published.Version}}}
			},
			refused: func(w writeFixture) call {
				return call{"POST", "/admin/api/events/999/unpublish", req{body: map[string]any{"version": w.published.Version}}}
			},
		},
		{
			route: "POST /admin/api/events/{id}/copy",
			ok: func(w writeFixture) call {
				return call{"POST", "/admin/api/events/" + itoa(w.published.ID) + "/copy", req{}}
			},
			refused: func(writeFixture) call { return call{"POST", "/admin/api/events/999/copy", req{}} },
		},
		{
			route: "DELETE /admin/api/events/{id}",
			ok: func(w writeFixture) call {
				return call{"DELETE", "/admin/api/events/" + itoa(w.published.ID), req{body: map[string]any{"version": w.published.Version}}}
			},
			refused: func(writeFixture) call { return call{"DELETE", "/admin/api/events/999", req{}} },
		},
		{
			route: "POST /admin/api/photos",
			ok: func(writeFixture) call {
				body, ctype := multipartBody(t, "ny.jpg", upload)
				return call{"POST", "/admin/api/photos", req{body: body, ctype: ctype}}
			},
			refused: func(writeFixture) call {
				return call{"POST", "/admin/api/photos", req{body: "no parts", ctype: "text/plain"}}
			},
			enqueued: func(writeFixture) []string { return []string{hex.EncodeToString(uploadSum[:])} },
		},
		{
			route: "PUT /admin/api/photos/{id}",
			ok: func(w writeFixture) call {
				return call{"PUT", "/admin/api/photos/" + itoa(w.main.ID), req{body: map[string]any{"alt": "Låven i snø", "photographerId": nil, "version": w.main.Version}}}
			},
			refused: func(w writeFixture) call {
				return call{"PUT", "/admin/api/photos/" + itoa(w.main.ID), req{body: map[string]any{"alt": " ", "photographerId": nil, "version": w.main.Version}}}
			},
		},
		{
			route: "PUT /admin/api/photos/{id}/crops",
			ok: func(w writeFixture) call {
				c := w.main.Crops[images.Card]
				return call{"PUT", "/admin/api/photos/" + itoa(w.main.ID) + "/crops", req{body: map[string]rectJSON{"card": {X: c.X - 10, Y: c.Y, W: c.W, H: c.H}}}}
			},
			refused: func(w writeFixture) call {
				return call{"PUT", "/admin/api/photos/" + itoa(w.main.ID) + "/crops", req{body: map[string]rectJSON{"card": {W: 10, H: 10}}}}
			},
			enqueued: func(w writeFixture) []string { return []string{w.main.SHA256} },
		},
		{
			route:    "DELETE /admin/api/photos/{id}",
			ok:       func(w writeFixture) call { return call{"DELETE", "/admin/api/photos/" + itoa(w.unused.ID), req{}} },
			refused:  func(w writeFixture) call { return call{"DELETE", "/admin/api/photos/" + itoa(w.main.ID), req{}} },
			enqueued: func(w writeFixture) []string { return []string{w.unused.SHA256} },
		},
		{
			route: "POST /admin/api/photos/{id}/prepare",
			ok: func(w writeFixture) call {
				return call{"POST", "/admin/api/photos/" + itoa(w.main.ID) + "/prepare", req{}}
			},
			refused: func(writeFixture) call { return call{"POST", "/admin/api/photos/999/prepare", req{}} },
			kept:    true,
		},
		{
			route: "POST /admin/api/photographers",
			ok: func(writeFixture) call {
				return call{"POST", "/admin/api/photographers", req{body: map[string]string{"name": "Kari"}}}
			},
			refused: func(writeFixture) call {
				return call{"POST", "/admin/api/photographers", req{body: map[string]string{"name": " "}}}
			},
		},
		{
			route: "PUT /admin/api/photographers/{id}",
			ok: func(w writeFixture) call {
				return call{"PUT", "/admin/api/photographers/" + itoa(w.photographer.ID), req{body: map[string]string{"name": "Ola Foto"}}}
			},
			refused: func(writeFixture) call {
				return call{"PUT", "/admin/api/photographers/999", req{body: map[string]string{"name": "X"}}}
			},
		},
		{
			route: "PUT /admin/api/gallery",
			ok: func(w writeFixture) call {
				return call{"PUT", "/admin/api/gallery", req{body: map[string]any{"photoIds": []int64{w.main.ID}, "seen": []int64{}}}}
			},
			refused: func(writeFixture) call {
				return call{"PUT", "/admin/api/gallery", req{body: map[string]any{"photoIds": []int64{999}, "seen": []int64{}}}}
			},
		},
	}

	covered := make([]string, len(tests))
	for i, tt := range tests {
		covered[i] = tt.route
	}

	require.ElementsMatch(t, writeRoutes(t), covered, "a write route without a row here")

	for _, tt := range tests {
		for _, refused := range []bool{false, true} {
			name := tt.route
			if refused {
				name += " refused"
			}

			t.Run(name, func(t *testing.T) {
				w := newWriteFixture(t)

				c := tt.ok(w)
				if refused {
					c = tt.refused(w)
				}

				rec := w.a.do(t, c.method, c.path, c.r)
				require.Equal(t, refused, rec.Code >= http.StatusBadRequest, "%d %s", rec.Code, rec.Body.String())

				page := w.a.get(t, "/", "If-None-Match", w.etag)

				if refused || tt.kept {
					require.Equal(t, http.StatusNotModified, page.Code, "the kept page stays")
					require.Empty(t, w.a.images.enqueued)

					return
				}

				require.Equal(t, http.StatusOK, page.Code, "the kept page is dropped")
				require.Contains(t, page.Body.String(), "Skjult")

				var want []string
				if tt.enqueued != nil {
					want = tt.enqueued(w)
				}

				require.Equal(t, want, w.a.images.enqueued)
			})
		}
	}
}

// writeRoutes is every route the server registers that is not a GET, except
// preview, which renders and stores nothing.
func writeRoutes(t *testing.T) []string {
	t.Helper()

	files, err := filepath.Glob("*.go")
	require.NoError(t, err)

	re := regexp.MustCompile(`HandleFunc\("((?:POST|PUT|DELETE|PATCH) [^"]+)"`)

	var out []string

	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}

		b, err := os.ReadFile(f)
		require.NoError(t, err)

		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			if m[1] != "POST /admin/api/preview" {
				out = append(out, m[1])
			}
		}
	}

	return out
}
