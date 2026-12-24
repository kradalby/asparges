package server

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/kradalby/kra/tsauth"
	"tailscale.com/tailcfg/peercap"

	"github.com/kradalby/asparges/images"
	"github.com/kradalby/asparges/pages"
)

// CapName is the Tailscale app capability that lets a tailnet user into the
// admin, with the value {"admin": true}. Reaching the node is not enough:
// Prometheus reaches it for /metrics. The policy file grants it as
//
//	"app": {"kradalby.no/cap/asparges": [{"admin": true}]}
const CapName peercap.Cap = "kradalby.no/cap/asparges"

// DevName is who every caller is in --dev, where there is no tailnet.
const DevName = "Utvikler"

// Photos is the photo store (images.Store) as the admin uses it.
type Photos interface {
	Intake(ctx context.Context, r io.Reader, record func(images.Original) error) (images.Original, error)
	Status(p images.Photo) images.Status
	Enqueue(sha256 string)
}

// AdminConfig is what the admin needs beyond the public site.
type AdminConfig struct {
	// Tailnet identifies callers on the tsnet listener. Required outside
	// --dev; in --dev the loopback listener stands in and every caller is
	// DevName.
	Tailnet tsauth.Tailnet
	Photos  Photos
}

func userOf(ctx context.Context) tsauth.User {
	u, _ := tsauth.UserFrom(ctx)
	return u
}

// Admin returns the admin: the JSON API under /admin/api/ and the app under
// /admin/, behind tsauth's capability, host and origin checks. Mount it on
// the tsnet listener only; in --dev, Public carries it. Its headers come
// from TailnetHeaders, or LocalHeaders in --dev.
func (s *Server) Admin() (http.Handler, error) {
	mux := http.NewServeMux()
	s.adminAPI(mux)
	mux.HandleFunc("/admin/api/", func(w http.ResponseWriter, r *http.Request) {
		s.writeProblems(w, r, http.StatusNotFound, []problem{{Code: codeNotFound}}, nil)
	})
	// Every other address under /admin/ is the document the app runs in; its
	// files come from /static/, which the listener serves beside it. No
	// method in the pattern: "GET /admin/" would conflict with the
	// method-less "/admin/api/".
	mux.Handle("/admin/", pages.AdminHandler())

	h, err := tsauth.Require(tsauth.Config{
		Cap:     CapName,
		Tailnet: s.cfg.Admin.Tailnet,
		Dev:     s.cfg.Dev,
		DevUser: tsauth.User{Name: DevName, Login: "dev"},
		Deny:    s.deny,
		Log:     s.cfg.Log,
	}, mux)
	if err != nil {
		return nil, fmt.Errorf("admin: %w", err)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Set before the checks, so refusals carry it too.
		w.Header().Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	}), nil
}

// denialCodes are tsauth's refusals in the API's words.
var denialCodes = map[string]string{
	tsauth.CodeForbidden:   codeForbidden,
	tsauth.CodeWrongHost:   codeWrongHost,
	tsauth.CodeCrossOrigin: codeCrossOrigin,
}

// deny writes a refusal; tsauth has logged it.
func (s *Server) deny(w http.ResponseWriter, r *http.Request, d tsauth.Denial) {
	if strings.HasPrefix(r.URL.Path, "/admin/api/") {
		code, ok := denialCodes[d.Code]
		if !ok {
			code = codeForbidden
		}

		s.writeProblems(w, r, http.StatusForbidden, []problem{{Code: code}}, nil)

		return
	}

	http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
}

// audit logs who changed what, for every admin write that committed.
func (s *Server) audit(r *http.Request, action string, attrs ...any) {
	u := userOf(r.Context())
	s.cfg.Log.InfoContext(r.Context(), "admin: "+action,
		append([]any{slog.String("user", u.Login), slog.String("node", u.Node)}, attrs...)...)
}

// maxLogPath bounds a request path in the log: the caller chooses it.
const maxLogPath = 128

func logPath(p string) string {
	if len(p) > maxLogPath {
		return p[:maxLogPath] + "…"
	}

	return p
}
