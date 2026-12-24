package pages

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kradalby/kra/golden"

	"github.com/kradalby/asparges/static"
	"github.com/kradalby/asparges/ui"
)

func TestAdmin(t *testing.T) {
	got := Admin().Render()

	golden.HTML(t, "admin", got)
	require.Contains(t, got, static.Assets.URL("admin.css"))
	require.Contains(t, got, static.Assets.URL("admin.js"))
	require.NotContains(t, got, "site.css", "the admin has its own stylesheet")
	require.NotContains(t, got, ui.UmamiOrigin, "admin visits are not site visits")
}

func TestAdminHandler(t *testing.T) {
	want := Admin().Render()

	for _, target := range []string{"/admin/", "/admin/arrangementer/12", "/admin/galleri"} {
		t.Run(target, func(t *testing.T) {
			rec := httptest.NewRecorder()
			AdminHandler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))

			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, want, rec.Body.String())
			require.Equal(t, "text/html; charset=utf-8", rec.Header().Get("Content-Type"))
			require.Equal(t, "no-cache", rec.Header().Get("Cache-Control"))
		})
	}
}

func TestAdminHandlerRefusesWrites(t *testing.T) {
	rec := httptest.NewRecorder()
	AdminHandler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/admin/", nil))

	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	require.Equal(t, "GET, HEAD", rec.Header().Get("Allow"))
}
