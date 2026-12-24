package static

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

var (
	fontFaceBlock = regexp.MustCompile(`@font-face\{([^}]*)\}`)
	faceFamily    = regexp.MustCompile(`font-family:\s*"?([^;"}]+)"?`)
	faceURL       = regexp.MustCompile(`url\(([^)]+)\)`)
	varDecl       = regexp.MustCompile(`(--[\w-]+):`)
	varFallback   = regexp.MustCompile(`var\((--[\w-]+),[^)]*\)`)
	familyValue   = regexp.MustCompile(`(font-family|--font-[\w-]+|--default-[\w-]*font-family):([^;}]+)`)
)

// CSS generic families need no @font-face: the browser always has one.
var genericFamilies = []string{"serif", "sans-serif", "monospace", "cursive", "fantasy", "system-ui", "math", "emoji", "fangsong"}

// deviceFamilies are taken from the visitor's device on purpose, as the old
// site did (theme.css); any other family must be embedded.
var deviceFamilies = []string{
	"Avenir",
	"ui-sans-serif", "-apple-system", "BlinkMacSystemFont", "Segoe UI", "Roboto", "Helvetica Neue", "Arial",
	"Noto Sans", "Apple Color Emoji", "Segoe UI Emoji", "Segoe UI Symbol", "Noto Color Emoji",
}

// The font check: every family a served stylesheet asks for is generic,
// the device's or embedded, and every @font-face points at a file in the
// binary.
// A var() fallback only counts when its variable is undefined, since only
// then can the browser reach it.
func TestFontsAreEmbedded(t *testing.T) {
	for _, sheet := range []string{"site.css", "admin.css"} {
		t.Run(sheet, func(t *testing.T) {
			css, ok := Assets.Bytes(sheet)
			require.True(t, ok)
			checkFonts(t, string(css))
		})
	}
}

func checkFonts(t *testing.T, css string) {
	t.Helper()

	faces := map[string]bool{}

	for _, block := range fontFaceBlock.FindAllStringSubmatch(css, -1) {
		family := faceFamily.FindStringSubmatch(block[1])
		require.NotNil(t, family, "@font-face without font-family: %s", block[0])
		faces[family[1]] = true

		for _, u := range faceURL.FindAllStringSubmatch(block[1], -1) {
			src := strings.Trim(u[1], `"'`)
			name, _, ok := strings.Cut(strings.TrimPrefix(src, Prefix), "?v=")
			require.True(t, ok, "font URL %s is not content-hashed", u[1])

			_, ok = Assets.Bytes(name)
			require.True(t, ok, "@font-face %s: %s is not embedded", family[1], name)
			require.Equal(t, Assets.URL(name), src, "@font-face %s: stale hash", family[1])
		}
	}

	require.NotEmpty(t, faces)

	defined := map[string]bool{}
	for _, m := range varDecl.FindAllStringSubmatch(css, -1) {
		defined[m[1]] = true
	}

	rules := fontFaceBlock.ReplaceAllString(css, "")
	rules = varFallback.ReplaceAllStringFunc(rules, func(m string) string {
		if v := varFallback.FindStringSubmatch(m)[1]; defined[v] {
			return "var(" + v + ")"
		}

		return m
	})

	for _, m := range familyValue.FindAllStringSubmatch(rules, -1) {
		// v4 keeps weights in their own --font-weight-* namespace.
		if strings.HasPrefix(m[1], "--font-weight-") {
			continue
		}

		for f := range strings.SplitSeq(m[2], ",") {
			f = strings.Trim(strings.TrimSpace(f), `"'`)
			if strings.HasPrefix(f, "var(") || slices.Contains(genericFamilies, f) || slices.Contains(deviceFamilies, f) {
				continue
			}

			require.True(t, faces[f], "the stylesheet asks for font %q but embeds no @font-face for it (%s)", f, m[0])
		}
	}
}

// What the site serves under /static/: built and committed files, never
// their sources.
func TestHandler(t *testing.T) {
	cssURL := Assets.URL("site.css")
	_, hash, _ := strings.Cut(cssURL, "?v=")

	tests := []struct {
		name        string
		target      string
		header      http.Header
		wantCode    int
		wantType    string
		wantCaching string
	}{
		{name: "hashed", target: cssURL, wantCode: http.StatusOK, wantType: "text/css; charset=utf-8", wantCaching: "public, max-age=31536000, immutable"},
		{name: "no-hash", target: "/static/fonts/Hoftype-Cardillac.woff2", wantCode: http.StatusOK, wantType: "font/woff2", wantCaching: "no-cache"},
		{name: "committed-file", target: Assets.URL("favicon.svg"), wantCode: http.StatusOK, wantType: "image/svg+xml", wantCaching: "public, max-age=31536000, immutable"},
		{name: "revalidate", target: cssURL, header: http.Header{"If-None-Match": {`"` + hash + `"`}}, wantCode: http.StatusNotModified, wantCaching: "public, max-age=31536000, immutable"},
		{name: "source-not-served", target: "/static/input.css", wantCode: http.StatusNotFound},
		{name: "manifest-not-served", target: "/static/" + photoManifest, wantCode: http.StatusNotFound},
		{name: "traversal", target: "/static/../static.go", wantCode: http.StatusNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tt.target, nil)
			for k, v := range tt.header {
				req.Header[k] = v
			}

			rec := httptest.NewRecorder()
			Assets.Handler().ServeHTTP(rec, req)

			require.Equal(t, tt.wantCode, rec.Code)

			if tt.wantType != "" {
				require.Equal(t, tt.wantType, rec.Header().Get("Content-Type"))
			}

			if tt.wantCaching != "" {
				require.Equal(t, tt.wantCaching, rec.Header().Get("Cache-Control"))
			}
		})
	}
}

// Without the built stylesheet the binary says how to build it.
func TestLoadWithoutDist(t *testing.T) {
	_, err := load(fstest.MapFS{"files/a.png": {}})
	require.ErrorContains(t, err, "go generate ./static")
}

// A dist/ built before an app existed fails at start, naming the file.
func TestLoadStaleDist(t *testing.T) {
	_, err := load(fstest.MapFS{
		"files/a.png":     {},
		"dist/site.css":   {},
		"dist/admin.css":  {},
		"dist/admin.js":   {},
		"dist/gallery.js": {},
	})
	require.ErrorContains(t, err, "calendar.js missing: run go generate ./static")
}
