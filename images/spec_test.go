package images

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/require"
)

const testSHA = "3fa91c2e5b8d4f6a7c9e0b1d2f3a4b5c6d7e8f9011223344556677889900aabb"

func TestSpecNames(t *testing.T) {
	r := Rect{X: 700, Y: 150, W: 480, H: 600}
	id := Key("").id(testSHA, Card, r)
	s := VariantSpec{Photo: testSHA, Kind: Card, Crop: id, Width: 480, Format: AVIF}

	v := fmt.Sprintf("v%d", PipelineVersion)
	require.Len(t, id, 16)
	require.Equal(t, v+"/"+testSHA+"/card-"+id+"-480.avif", s.Name())
	require.Equal(t, "/img/"+s.Name(), s.URL())
	require.Equal(t,
		filepath.Join("variants", v, "3f", testSHA, "card-"+id+"-480.avif"),
		s.Path())

	s.Format = JPEG
	require.True(t, strings.HasSuffix(s.URL(), "-480.jpg"), s.URL())
}

const testKey = Key("abcdefghijklmnopqrstuvwxyz")

// A crop's id changes with anything that makes it another picture: the
// rectangle, the kind, the photo; and with the key.
func TestKeyIDChangesWithCrop(t *testing.T) {
	a := Rect{X: 0, Y: 0, W: 800, H: 1000}
	b := a
	b.X = 1
	require.Equal(t, testKey.id(testSHA, Card, a), testKey.id(testSHA, Card, Rect{W: 800, H: 1000}))
	require.NotEqual(t, testKey.id(testSHA, Card, a), testKey.id(testSHA, Card, b))
	require.NotEqual(t, testKey.id(testSHA, Card, a), testKey.id(testSHA, Full, a))
	require.NotEqual(t, testKey.id(testSHA, Card, a), testKey.id(strings.Repeat("0", 64), Card, a))
	require.NotEqual(t, testKey.id(testSHA, Card, a), Key("").id(testSHA, Card, a))
}

func TestParseURLRoundTrip(t *testing.T) {
	crop := testKey.id(testSHA, Banner, Rect{X: 1, Y: 2, W: 1600, H: 900})
	for _, k := range kinds {
		for _, f := range formats {
			for _, w := range widths {
				s := VariantSpec{Photo: testSHA, Kind: k, Crop: crop, Width: w, Format: f}
				got, err := ParseURL(s.URL())
				require.NoError(t, err, s.URL())
				require.Equal(t, s, got)
			}
		}
	}

	// And every name a photo has.
	p := Photo{SHA256: testSHA, Width: 3000, Height: 2000, Key: testKey}
	for _, s := range Expected(p) {
		got, err := ParseURL(s.URL())
		require.NoError(t, err, s.URL())
		require.Equal(t, s, got)
	}
}

func TestParseURLRejects(t *testing.T) {
	good := VariantSpec{Photo: testSHA, Kind: Card, Crop: "0123abcd4567ef89", Width: 800, Format: WebP}.URL()
	_, err := ParseURL(good)
	require.NoError(t, err)

	bad := []string{
		"",
		"/img/",
		strings.Replace(good, fmt.Sprintf("/v%d/", PipelineVersion), fmt.Sprintf("/v%d/", PipelineVersion+1), 1),
		strings.Replace(good, "/v", "/v0", 1),
		strings.Replace(good, "3fa9", "3FA9", 1),
		strings.Replace(good, testSHA, testSHA[:63], 1),
		strings.Replace(good, "card-", "poster-", 1),
		strings.Replace(good, "0123abcd4567ef89", "0123abcd4567ef8", 1),
		strings.Replace(good, "0123abcd4567ef89", "0123abcd", 1),
		strings.Replace(good, "-800.", "-0800.", 1),
		strings.Replace(good, "-800.", "-.", 1),
		strings.Replace(good, ".webp", ".jpeg", 1),
		strings.Replace(good, ".webp", ".png", 1),
		good + "/",
		good + "?x=1",
		strings.Replace(good, "/img/", "/img//", 1),
		strings.Replace(good, "/img/", "/img/../", 1),
		strings.Replace(good, "/img/", "/static/", 1),
	}
	for _, u := range bad {
		_, err := ParseURL(u)
		require.ErrorIs(t, err, ErrNotFound, u)
	}
}

// fakeCatalog stands in for the database in every test of this package.
type fakeCatalog struct {
	mu     sync.Mutex
	photos map[string]Photo
	err    error
	// onPhoto runs once, in the next Photo lookup once it has read the
	// catalogue: what the admin does while the queue works.
	onPhoto func(sha string)
	// onStoring runs in every Storing.
	onStoring func(sha string)
	forgotten []string
}

func newFakeCatalog() *fakeCatalog { return &fakeCatalog{photos: map[string]Photo{}} }

func (c *fakeCatalog) put(p Photo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.photos[p.SHA256] = p
}

func (c *fakeCatalog) remove(sha string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.photos, sha)
}

func (c *fakeCatalog) Photo(_ context.Context, sha string) (Photo, error) {
	c.mu.Lock()
	hook := c.onPhoto
	c.onPhoto = nil
	p, ok := c.photos[sha]
	err := c.err
	c.mu.Unlock()

	if hook != nil {
		hook(sha)
	}

	switch {
	case err != nil:
		return Photo{}, err
	case !ok:
		return Photo{}, fmt.Errorf("photo %s: %w", sha, ErrNotFound)
	}

	return p, nil
}

// Hold holds nothing off: site's tests prove the database's does.
func (c *fakeCatalog) Hold(ctx context.Context, sha string, fn func(Photo) error) error {
	p, err := c.Photo(ctx, sha)
	if err != nil {
		return err
	}

	return fn(p)
}

func (c *fakeCatalog) Storing(_ context.Context, sha string) error {
	if c.onStoring != nil {
		c.onStoring(sha)
	}

	return nil
}

func (c *fakeCatalog) Forgotten(_ context.Context, sha string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forgotten = append(c.forgotten, sha)

	return nil
}

// statusOf is s.Status of the photo the catalogue has as sha.
func statusOf(t require.TestingT, s *Store, sha string) Status {
	p, err := s.cat.Photo(context.Background(), sha)
	require.NoError(t, err)

	return s.Status(p)
}

func (c *fakeCatalog) Photos(context.Context) ([]Photo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return nil, c.err
	}

	return slices.Collect(maps.Values(c.photos)), nil
}

// A poster or a long screenshot: no width whose height WebP or AVIF refuse,
// in any format, so every <source> a page lists can be built.
func TestGroupsTallPhoto(t *testing.T) {
	p := Photo{SHA256: testSHA, MIME: "image/png", Width: 1100, Height: 17000}

	gs := groups(p)
	require.Equal(t, Full, gs[0].kind)
	require.Equal(t, ladder(480, 800), func() []string {
		out := make([]string, 0, len(gs[0].specs))
		for _, s := range gs[0].specs {
			out = append(out, fmt.Sprintf("%s/%d", s.Format, s.Width))
		}

		return out
	}())

	for _, s := range Expected(p) {
		require.LessOrEqual(t, s.Kind.height(Rect{W: p.Width, H: p.Height}, s.Width), maxSide, s.Name())
	}

	for _, g := range groups(Photo{SHA256: testSHA, Width: 480, Height: 16384}) {
		require.NotEqual(t, Full, g.kind, "no width of the whole photo fits")
	}
}

func TestGroupsLadder(t *testing.T) {
	card := Rect{X: 0, Y: 0, W: 1000, H: 1250}
	banner := Rect{X: 0, Y: 0, W: 3000, H: 1687}
	share := Rect{X: 0, Y: 0, W: 1200, H: 630}
	p := Photo{
		SHA256: testSHA, MIME: "image/jpeg", Width: 3000, Height: 2000,
		Crops: map[Kind]Rect{Card: card, Banner: banner, Share: share},
	}

	got := map[Kind][]string{}
	for _, g := range groups(p) {
		for _, s := range g.specs {
			require.Equal(t, p.Key.id(p.SHA256, g.kind, g.rect), s.Crop)
			got[g.kind] = append(got[g.kind], fmt.Sprintf("%s/%d", s.Format, s.Width))
		}
	}

	want := map[Kind][]string{
		// Never wider than the crop, and the crop's own width on top.
		Card:   ladder(480, 800, 1000),
		Banner: ladder(480, 800, 1200, 1600, 2000),
		Share:  {"jpeg/1200"},
		Full:   ladder(480, 800, 1200, 1600, 2000),
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Fatalf("groups (-want +got):\n%s", d)
	}

	require.Len(t, Expected(p), 9+15+1+15)
}

func TestRungs(t *testing.T) {
	for _, tt := range []struct {
		crop int
		want []int
	}{
		{400, []int{400}}, // under the first step: the crop alone
		{480, []int{480}},
		{500, []int{480}},             // within topSlack of 480
		{768, []int{480, 768}},        // a small original
		{1000, []int{480, 800, 1000}}, // between rungs
		{1210, []int{480, 800, 1200}}, // within topSlack of 1200
		{1824, []int{480, 800, 1200, 1600, 1824}},
		{2000, []int{480, 800, 1200, 1600, 2000}},
		{2106, []int{480, 800, 1200, 1600, 2000}}, // the ladder's top caps it
		{2400, []int{480, 800, 1200, 1600, 2000}},
	} {
		require.Equal(t, tt.want, rungs(tt.crop), "crop %d", tt.crop)
	}
}

// A photo between rungs is offered at its own width: the largest variant is
// the photo, so the page and the share image are as sharp as it allows.
func TestRefForPhotoBetweenRungs(t *testing.T) {
	p := Photo{SHA256: testSHA, MIME: "image/jpeg", Width: 768, Height: 1024}

	ref, err := RefFor(p, Full)
	require.NoError(t, err)
	require.Equal(t, 768, ref.Width)
	require.Equal(t, 1024, ref.Height)
	require.Len(t, ref.Variants, 6)

	// The crop tool takes it too.
	require.Contains(t, PreviewURL(p), "-768.jpg")
}

func ladder(ws ...int) []string {
	out := make([]string, 0, len(ws)*len(formats))
	for _, f := range formats {
		for _, w := range ws {
			out = append(out, fmt.Sprintf("%s/%d", f, w))
		}
	}

	return out
}

func TestGroupsSkipBadCrops(t *testing.T) {
	p := Photo{
		SHA256: testSHA, Width: 1000, Height: 800,
		Crops: map[Kind]Rect{
			Card:   {X: 0, Y: 0, W: 640, H: 800},
			Banner: {X: 0, Y: 0, W: 2000, H: 1125}, // bigger than the photo
			Share:  {X: 0, Y: 0, W: 1000, H: 525},  // under 1200
		},
	}

	got := make([]Kind, 0, len(kinds))
	for _, g := range groups(p) {
		got = append(got, g.kind)
	}

	require.Equal(t, []Kind{Full, Card}, got)
}

// A crop older rules allowed, too narrow or a little off the shape, is cut
// from inside itself: soft, never more of the photo than the admin chose.
func TestGroupsCutOldCropsInside(t *testing.T) {
	narrow := Rect{X: 100, Y: 50, W: 704, H: 396} // under Banner's 800
	tall := Rect{X: 10, Y: 10, W: 600, H: 700}    // 4:5 is 600×750
	p := Photo{SHA256: testSHA, Width: 1000, Height: 800, Crops: map[Kind]Rect{Banner: narrow, Card: tall}}

	got := map[Kind]Rect{}
	for _, g := range groups(p) {
		got[g.kind] = g.rect
	}

	require.Equal(t, narrow, got[Banner])
	require.Equal(t, Rect{X: 30, Y: 10, W: 560, H: 700}, got[Card])

	ref, err := RefFor(p, Banner)
	require.NoError(t, err)
	require.Equal(t, [2]int{704, 396}, [2]int{ref.Width, ref.Height})
}

// A crop ValidateCrop takes a little off the shape, by the cropper's
// rounding or a client's, is cut from inside itself too: the files' window
// has the kind's height at its own width, so no rung reaches past the crop.
func TestGroupsCutSlackCropsInside(t *testing.T) {
	for _, tt := range []struct {
		kind Kind
		crop Rect
	}{
		{Card, Rect{X: 0, Y: 1143, W: 1500, H: 1857}}, // 4:5 wants 1875 rows
		{Card, Rect{X: 3, Y: 0, W: 481, H: 601}},
		{Card, Rect{X: 0, Y: 0, W: 1000, H: 1262}},
		{Banner, Rect{X: 0, Y: 2442, W: 1000, H: 558}},
		{Banner, Rect{X: 0, Y: 0, W: 2000, H: 1135}},
		{Share, Rect{X: 0, Y: 0, W: 1300, H: 676}},
	} {
		require.NoError(t, ValidateCrop(tt.kind, 2000, 3000, tt.crop), "%s %+v", tt.kind, tt.crop)

		p := Photo{SHA256: testSHA, Width: 2000, Height: 3000, Crops: map[Kind]Rect{tt.kind: tt.crop}}
		i := slices.IndexFunc(groups(p), func(g group) bool { return g.kind == tt.kind })
		require.GreaterOrEqual(t, i, 0, "%s %+v", tt.kind, tt.crop)

		r, c := groups(p)[i].rect, tt.crop
		require.True(t, r.X >= c.X && r.Y >= c.Y && r.X+r.W <= c.X+c.W && r.Y+r.H <= c.Y+c.H, "%s %+v cut as %+v", tt.kind, c, r)
		require.LessOrEqual(t, tt.kind.height(r, r.W), r.H, "%s %+v cut as %+v", tt.kind, c, r)
	}

	// One the build stays inside is its own window: its files keep their
	// names.
	for _, k := range CropKinds {
		for _, size := range [][2]int{{1000, 562}, {1000, 800}, {3000, 4000}, {1300, 683}, {2001, 1000}} {
			c, err := DefaultCrop(k, size[0], size[1])
			if err != nil {
				continue
			}

			p := Photo{SHA256: testSHA, Width: size[0], Height: size[1], Crops: map[Kind]Rect{k: c}}
			i := slices.IndexFunc(groups(p), func(g group) bool { return g.kind == k })
			require.Equal(t, c, groups(p)[i].rect, "%s on %v", k, size)
		}
	}

	// A stored share crop too short for its fixed size inside it gets no
	// share image, never an overflowing one.
	p := Photo{SHA256: testSHA, Width: 2000, Height: 3000, Crops: map[Kind]Rect{Share: {W: 1200, H: 629}}}
	_, err := RefFor(p, Share)
	require.ErrorIs(t, err, ErrNotFound)
}

// A crop narrower than the ladder's first step is built at its own width,
// not swapped for the whole photo.
func TestRefForNarrowCrop(t *testing.T) {
	p := Photo{SHA256: testSHA, Width: 1200, Height: 500}

	ref, err := RefFor(p, Card)
	require.NoError(t, err)
	require.Equal(t, [2]int{400, 500}, [2]int{ref.Width, ref.Height})
	require.Len(t, ref.Variants, len(formats))
	require.True(t, Card.Soft(ref.Width))

	// A photo too thin to cut the shape from has no such kind at all.
	_, err = RefFor(Photo{SHA256: testSHA, Width: 1200, Height: 1}, Banner)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestRefFor(t *testing.T) {
	card := Rect{X: 10, Y: 20, W: 1300, H: 1625}
	p := Photo{SHA256: testSHA, Width: 1500, Height: 2000, Crops: map[Kind]Rect{Card: card}}

	ref, err := RefFor(p, Card)
	require.NoError(t, err)
	require.Equal(t, 1200, ref.Width)
	require.Equal(t, 1500, ref.Height)
	require.Len(t, ref.Variants, 9)
	require.Equal(t, Variant{
		Format: AVIF, Width: 480,
		URL: VariantSpec{Photo: testSHA, Kind: Card, Crop: Key("").id(testSHA, Card, card), Width: 480, Format: AVIF}.URL(),
	}, ref.Variants[0])
	require.Equal(t, JPEG, ref.Variants[8].Format)
	require.Equal(t, 1200, ref.Variants[8].Width)

	full, err := RefFor(p, Full)
	require.NoError(t, err)
	require.Equal(t, 1500, full.Width)
	require.Equal(t, 2000, full.Height)

	// No crop chosen: the centred one.
	banner, err := RefFor(p, Banner)
	require.NoError(t, err)
	require.Equal(t, [2]int{1500, 843}, [2]int{banner.Width, banner.Height})

	_, err = RefFor(p, Share)
	require.ErrorIs(t, err, ErrNotFound)
}

// A portrait photo under Banner's MinWidth still shows as a banner: soft,
// but in the banner's shape, never the whole portrait.
func TestRefForTooSmallIsCentred(t *testing.T) {
	p := Photo{SHA256: testSHA, Width: 768, Height: 1024}

	ref, err := RefFor(p, Banner)
	require.NoError(t, err)
	require.Equal(t, [2]int{768, 432}, [2]int{ref.Width, ref.Height})
	require.True(t, Banner.Soft(ref.Width))

	_, err = RefFor(p, Share)
	require.ErrorIs(t, err, ErrNotFound)
}
