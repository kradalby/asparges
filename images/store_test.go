package images

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func fixture(t *testing.T, name string) string {
	t.Helper()

	p, err := filepath.Abs(filepath.Join("testdata", name))
	require.NoError(t, err)

	return p
}

func newTestStore(t *testing.T, cat Catalog, opts ...Option) *Store {
	t.Helper()

	s, err := New(t.TempDir(), cat, opts...)
	require.NoError(t, err, "the tests run the real vips: it must be on PATH")

	// Most tests drive the worker's steps by hand, as after Run's scan.
	s.scanned = true

	return s
}

// recorded is a row write that succeeds; tests put the catalogue row
// themselves when they need it.
func recorded(Original) error { return nil }

// intake stores a fixture through the real upload path.
func intake(t *testing.T, s *Store, name string) Original {
	t.Helper()

	return intakeAs(t, s, name, recorded)
}

// intakeAs is intake with record as the row write.
func intakeAs(t *testing.T, s *Store, name string, record func(Original) error) Original {
	t.Helper()

	f, err := os.Open(fixture(t, name))
	require.NoError(t, err)
	defer f.Close()

	o, err := s.Intake(context.Background(), f, record)
	require.NoError(t, err, name)

	return o
}

// photoOf turns an intake result into a catalogue row with the example crop
// of testdata/manifest.json as its card.
func photoOf(o Original) Photo {
	return Photo{
		SHA256: o.SHA256, MIME: o.MIME, Width: o.Width, Height: o.Height,
		Crops: map[Kind]Rect{Card: exampleCrop},
	}
}

// exampleCrop and the colours below are the scene in testdata/manifest.json.
var exampleCrop = Rect{X: 700, Y: 150, W: 480, H: 600}

// look decodes an output through PNG with vips, since Go reads neither AVIF
// nor WebP.
func look(t *testing.T, path string) image.Image {
	t.Helper()

	out := filepath.Join(t.TempDir(), "look.png")
	b, err := exec.Command("vips", "copy", path, out).CombinedOutput()
	require.NoError(t, err, "%s: %s", path, b)

	f, err := os.Open(out)
	require.NoError(t, err)
	defer f.Close()

	img, err := png.Decode(f)
	require.NoError(t, err)

	return img
}

func at(img image.Image, x, y int) color.NRGBA {
	return color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
}

func hasField(t *testing.T, path, field string) bool {
	t.Helper()

	out, err := exec.Command("vipsheader", "-f", field, path).CombinedOutput()
	if err != nil {
		require.Contains(t, string(out), "not found", path)
		return false
	}

	return true
}

func dims(t *testing.T, path string) (int, int) {
	t.Helper()

	out, err := exec.Command("vipsheader", "-f", "width", "-f", "height", path).Output()
	require.NoError(t, err, path)

	var w, h int
	_, err = fmt.Sscan(string(out), &w, &h)
	require.NoError(t, err)

	return w, h
}

func TestNewNeedsVips(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	_, err := New(t.TempDir(), newFakeCatalog())
	require.ErrorIs(t, err, ErrNoVips)
}

// A second process on the same folder is refused.
//
// Not parallel: a parallel test's fork holds the lock too, until its exec.
func TestClaimRefusesASecondProcess(t *testing.T) {
	root := t.TempDir()
	first, err := Claim(root)
	require.NoError(t, err)

	_, err = Claim(root)
	require.ErrorIs(t, err, ErrInUse)

	require.NoError(t, first.Close())
	second, err := Claim(root)
	require.NoError(t, err)
	require.NoError(t, second.Close())
}

// A start leaves no work files of a killed process and no variants of an
// older pipeline; the current version's files stay.
func TestNewCleansUp(t *testing.T) {
	root := t.TempDir()
	cur := VariantSpec{Photo: testSHA, Kind: Full, Crop: Key("").id(testSHA, Full, Rect{W: 1200, H: 800}), Width: 480, Format: JPEG}
	stale := []string{"tmp/upload-123", "tmp/build-9/scaled.v", "variants/v0/ab/" + testSHA + "/full-00000000-480.jpg"}

	for _, f := range append(stale, cur.Path()) {
		path := filepath.Join(root, f)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), dirPerm))
		require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
	}

	_, err := New(root, newFakeCatalog())
	require.NoError(t, err)

	for _, f := range stale {
		require.NoFileExists(t, filepath.Join(root, f))
	}

	require.NoDirExists(t, filepath.Join(root, "variants", "v0"))
	require.FileExists(t, filepath.Join(root, cur.Path()))

	tmp, err := os.ReadDir(filepath.Join(root, "tmp"))
	require.NoError(t, err)
	require.Empty(t, tmp)
}

func TestHandler(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)
	p := photoOf(intake(t, s, "upright.jpg"))
	cat.put(p)

	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	card := VariantSpec{Photo: p.SHA256, Kind: Card, Crop: p.Key.id(p.SHA256, Card, exampleCrop), Width: 480, Format: AVIF}

	do := func(method, path string, hdr ...string) (int, http.Header, []byte) {
		t.Helper()

		req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, nil)
		require.NoError(t, err)

		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}

		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()

		b, err := io.ReadAll(res.Body)
		require.NoError(t, err)

		return res.StatusCode, res.Header, b
	}

	// Not built yet: a 404 nobody keeps, and the request builds nothing.
	code, hdr, _ := do(http.MethodGet, card.URL())
	require.Equal(t, http.StatusNotFound, code)
	require.Equal(t, "no-store", hdr.Get("Cache-Control"))
	require.NoFileExists(t, s.path(card))

	require.NoError(t, s.prepare(t.Context(), p.SHA256))

	code, hdr, body := do(http.MethodGet, card.URL())
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "image/avif", hdr.Get("Content-Type"))
	require.Equal(t, "public, max-age=31536000, immutable", hdr.Get("Cache-Control"))
	require.NotEmpty(t, body)

	etag := hdr.Get("ETag")
	require.NotEmpty(t, etag)

	code, _, _ = do(http.MethodGet, card.URL(), "If-None-Match", etag)
	require.Equal(t, http.StatusNotModified, code)

	code, _, part := do(http.MethodGet, card.URL(), "Range", "bytes=0-9")
	require.Equal(t, http.StatusPartialContent, code)
	require.Equal(t, body[:10], part)

	jpeg := card
	jpeg.Format = JPEG
	code, hdr, _ = do(http.MethodHead, jpeg.URL())
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "image/jpeg", hdr.Get("Content-Type"))

	code, _, _ = do(http.MethodPost, card.URL())
	require.Equal(t, http.StatusMethodNotAllowed, code)

	old := card
	old.Crop = "00000000"
	for _, path := range []string{old.URL(), "/img/", "/img/v1/../../etc/passwd", card.URL() + ".bak"} {
		code, _, _ := do(http.MethodGet, path)
		require.Equal(t, http.StatusNotFound, code, path)
	}

	// An empty file, as a damaged disk or restore leaves one, is missing:
	// never cached, not ready, and built again.
	require.NoError(t, os.Truncate(s.path(card), 0))
	code, hdr, _ = do(http.MethodGet, card.URL())
	require.Equal(t, http.StatusNotFound, code)
	require.Equal(t, "no-store", hdr.Get("Cache-Control"))
	require.NotEqual(t, StateReady, s.Status(p).State)

	require.NoError(t, s.prepare(t.Context(), p.SHA256))
	code, _, body = do(http.MethodGet, card.URL())
	require.Equal(t, http.StatusOK, code)
	require.NotEmpty(t, body)
	require.Equal(t, StateReady, s.Status(p).State)
}

// The first file built must show as an increase from zero.
func TestBuiltStartsAtZero(t *testing.T) {
	require.Equal(t, len(kinds)*len(formats), testutil.CollectAndCount(metricBuilt))
}

// Not parallel, as the gauge is shared.
func TestFailedPhotosAreCounted(t *testing.T) {
	cat := newFakeCatalog()
	s := newTestStore(t, cat)
	prepare := func() float64 {
		s.Enqueue(testSHA)
		require.Zero(t, testutil.ToFloat64(metricFailed), "asking again forgets the failure")
		require.True(t, s.step(t.Context()))

		return testutil.ToFloat64(metricFailed)
	}

	p := Photo{SHA256: testSHA, MIME: "image/jpeg", Width: 1200, Height: 800}
	cat.put(p)
	require.InDelta(t, 1, prepare(), 0, "original missing")

	b, err := os.ReadFile(fixture(t, "truncated.jpg"))
	require.NoError(t, err)

	orig := s.originalPath(p.SHA256, p.MIME)
	require.NoError(t, os.MkdirAll(filepath.Dir(orig), dirPerm))
	require.NoError(t, os.WriteFile(orig, []byte("not a photo"), 0o600))
	require.InDelta(t, 1, prepare(), 0, "original unreadable")

	require.NoError(t, os.WriteFile(orig, b, 0o600))
	require.InDelta(t, 1, prepare(), 0, "build failed")

	cat.remove(testSHA)
	require.Zero(t, prepare(), "photo deleted")
}
