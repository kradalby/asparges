// Package images owns every image file of asparges: the uploaded originals,
// the web variants derived from them with the vips CLI, and their names and
// URLs. Nothing else reads or writes the image folders.
package images

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
)

// PipelineVersion names the variants folder. Bump it whenever anything that
// changes output files or their names changes: vips flags, the encoder
// settings below, the width ladder, the kinds or Key.id. The next start
// deletes the old folder and the queue rebuilds every photo under the new one.
const PipelineVersion = 2

// Encoder settings, chosen once for every variant. keep=none strips EXIF
// (GPS), XMP, IPTC and ICC; outputs are sRGB, which browsers assume.
const (
	avifOptions = "[Q=50,effort=4,keep=none]"
	webpOptions = "[Q=80,effort=4,keep=none]"
	jpegOptions = "[Q=82,optimize-coding=true,interlace=true,background=255,keep=none]"
)

// widths is the ladder every kind but Share is cut into; see rungs.
var widths = []int{480, 800, 1200, 1600, 2000}

// topSlack: a crop at most this much wider than the rung below it gets no
// file at its own width, which would cost bytes and show nothing.
const topSlack = 1.1

// rungs are the widths a crop w pixels wide is cut into: the ladder's steps
// up to w, never upscaling, and w itself on top when it lies between steps,
// so the sharpest file is always the crop's own pixels. A crop narrower than
// the first step gets w alone: soft, but the crop. Adding a top rung never
// renames or changes another file.
func rungs(w int) []int {
	if w < widths[0] {
		return []int{w}
	}

	var out []int
	for _, r := range widths {
		if r <= w {
			out = append(out, r)
		}
	}

	if len(out) > 0 && w < widths[len(widths)-1] && float64(w) > float64(out[len(out)-1])*topSlack {
		out = append(out, w)
	}

	return out
}

// formats is also the order a <picture> lists its sources in: best first.
var formats = []Format{AVIF, WebP, JPEG}

// Share images are what Facebook and friends recommend; they get exactly one
// JPEG because some scrapers cannot read anything else.
const (
	shareWidth  = 1200
	shareHeight = 630
)

// ErrNotFound means the variant, photo or crop does not exist or is not
// current. The HTTP handler turns it into a 404.
var ErrNotFound = errors.New("not found")

// Kind is the use a variant is cut for.
type Kind string

const (
	Card   Kind = "card"   // 4:5, event list
	Banner Kind = "banner" // 16:9, top of an event page
	Share  Kind = "share"  // 1200×630, Open Graph
	Full   Kind = "full"   // uncropped, gallery and lightbox
)

var kinds = []Kind{Card, Banner, Share, Full}

// CropKinds are the kinds the admin chooses a crop for. Full always uses the
// whole photo.
var CropKinds = []Kind{Card, Banner, Share}

// aspect returns the kind's width:height ratio, or 0, 0 for Full.
func (k Kind) aspect() (int, int) {
	switch k {
	case Card:
		return 4, 5
	case Banner:
		return 16, 9
	case Share:
		return shareWidth, shareHeight
	case Full:
		return 0, 0
	default:
		return 0, 0
	}
}

// Rect is a crop in upright source pixels: the frame after EXIF orientation,
// the one Intake reports and the admin preview (our own Full variant) shows.
type Rect struct {
	X, Y, W, H int
}

// Within reports whether r lies inside a w×h photo. No sum: an origin near
// the int limit must not wrap past the check.
func (r Rect) Within(w, h int) bool {
	return r.X >= 0 && r.Y >= 0 && r.W > 0 && r.H > 0 && r.W <= w && r.H <= h && r.X <= w-r.W && r.Y <= h-r.H
}

// VariantSpec names one variant file. Path, URL and ParseURL are the only
// way names are made or read.
type VariantSpec struct {
	Photo  string // hex sha256 of the original
	Kind   Kind
	Crop   string // Key.id of the crop it is cut from
	Width  int
	Format Format
}

func (f Format) ext() string {
	if f == JPEG {
		return "jpg"
	}

	return string(f)
}

func (s VariantSpec) file() string {
	return fmt.Sprintf("%s-%s-%d.%s", s.Kind, s.Crop, s.Width, s.Format.ext())
}

// Name is the variant's path below a URL prefix: v<pipeline>/<sha>/<file>.
func (s VariantSpec) Name() string {
	return fmt.Sprintf("v%d/%s/%s", PipelineVersion, s.Photo, s.file())
}

// URL is the public address of the variant.
func (s VariantSpec) URL() string { return "/img/" + s.Name() }

// Path is the variant's file below the store root. The sha prefix folder
// keeps directories small.
func (s VariantSpec) Path() string {
	return filepath.Join("variants", fmt.Sprintf("v%d", PipelineVersion), s.Photo[:2], s.Photo, s.file())
}

var urlRE = regexp.MustCompile(`^/img/v([0-9]+)/([0-9a-f]{64})/(card|banner|share|full)-([0-9a-f]{16})-([0-9]+)\.(avif|webp|jpg)$`)

// ParseURL reads a URL made by VariantSpec.URL. Anything else, including an
// older pipeline version, is ErrNotFound.
func ParseURL(u string) (VariantSpec, error) {
	m := urlRE.FindStringSubmatch(u)
	if m == nil || m[1] != strconv.Itoa(PipelineVersion) {
		return VariantSpec{}, ErrNotFound
	}

	w, err := strconv.Atoi(m[5])
	if err != nil {
		return VariantSpec{}, ErrNotFound
	}

	f := Format(m[6])
	if m[6] == "jpg" {
		f = JPEG
	}

	s := VariantSpec{Photo: m[2], Kind: Kind(m[3]), Crop: m[4], Width: w, Format: f}
	// One spelling per spec: rejects leading zeros and the like.
	if s.URL() != u {
		return VariantSpec{}, ErrNotFound
	}

	return s, nil
}

// Format is the encoding of one variant file.
type Format string

const (
	AVIF Format = "avif"
	WebP Format = "webp"
	JPEG Format = "jpeg"
)

// Variant is one file a browser can pick for a photo.
type Variant struct {
	Format Format
	Width  int
	URL    string
}

// Ref is what a page needs to show a photo. Width and Height are the
// intrinsic pixel size of the largest variant.
type Ref struct {
	Width, Height int
	Variants      []Variant
}

var shaRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// maxSide is the most pixels a WebP or AVIF file may have on a side; JPEG
// allows 65535.
const maxSide = 16383

// Photo is what this package needs to know about one photo row.
type Photo struct {
	SHA256 string // of the original; also its file name
	MIME   string // as Intake returned it
	// Upright size, as Intake returned it. Crops are in this frame.
	Width, Height int
	// The current crop per kind. Full is implicit and never listed.
	Crops map[Kind]Rect
	// Key names the photo's variants; see Key.
	Key Key
}

// Catalog is the database's view of photos: the source of truth for which
// photos and crops exist, and so for which files may exist.
type Catalog interface {
	// Photo returns the photo whose original has this sha256, or an error
	// wrapping ErrNotFound.
	Photo(ctx context.Context, sha256 string) (Photo, error)
	// Hold runs fn on the photo as Photo returns it, and no change to the
	// catalogue commits until fn returns.
	Hold(ctx context.Context, sha256 string, fn func(Photo) error) error
	// Photos returns every photo; Run builds what they miss at start.
	Photos(ctx context.Context) ([]Photo, error)
	// Storing is told before an upload's files go into place, so that a
	// crash before its row is written leaves a record (see Forgotten).
	Storing(ctx context.Context, sha256 string) error
	// Forgotten is told that a photo it does not have has lost its files,
	// so it need not name that photo again.
	Forgotten(ctx context.Context, sha256 string) error
}

// group is the variants of one kind of one photo: one decode, many files.
type group struct {
	kind  Kind
	rect  Rect
	specs []VariantSpec // in formats order, then by width
}

// height is the pixel height of a variant w pixels wide cut from r.
func (k Kind) height(r Rect, w int) int {
	an, ad := k.aspect()
	if an == 0 {
		return int(math.Round(float64(w) * float64(r.H) / float64(r.W)))
	}

	return w * ad / an
}

// groups lists the variants a photo should have, Full first because the
// admin preview shows it; a photo too narrow for Full has none, one too
// tall for any of its sizes has no Full. A kind never shows more of the
// photo than its crop.
func groups(p Photo) []group {
	if !shaRE.MatchString(p.SHA256) {
		return nil
	}

	var out []group

	for _, k := range []Kind{Full, Card, Banner, Share} {
		var r Rect

		stored, ok := p.Crops[k]

		switch {
		case k == Full:
			var err error
			if r, err = DefaultCrop(Full, p.Width, p.Height); err != nil {
				return nil
			}
		case ok:
			if !stored.Within(p.Width, p.Height) {
				continue
			}

			// The build cuts the kind's height at the crop's width from its
			// top. Where that would pass its bottom, the slack's short side
			// or a crop older rules allowed, the shape is cut from inside it
			// instead. The window, not the crop, names the files (Key.id),
			// so bytes and name change together.
			r = stored
			if ValidateCrop(k, p.Width, p.Height, stored) != nil || k.height(stored, stored.W) > stored.H {
				r = CentredCrop(k, stored.W, stored.H)
				r.X, r.Y = r.X+stored.X, r.Y+stored.Y
			}

			// Share's fixed size would overflow a narrower window.
			if k == Share && r.W < shareWidth {
				continue
			}
		case k == Share:
			// Fixed size, never upscaled: no crop, no share image.
			continue
		default:
			// No crop chosen, most often because the photo is under the
			// kind's MinWidth: its centred crop, soft, still has the shape
			// the page draws, where the whole photo would not.
			r = CentredCrop(k, p.Width, p.Height)
		}

		g := group{kind: k, rect: r}
		ws, fs := rungs(r.W), formats
		if k == Share {
			ws, fs = []int{shareWidth}, []Format{JPEG}
		}

		// Every format must exist at every width a page offers, and have a row.
		ws = slices.DeleteFunc(ws, func(w int) bool { h := k.height(r, w); return h > maxSide || h < 1 })

		id := p.Key.id(p.SHA256, k, r) // a hash: once per group, not per file
		for _, f := range fs {
			for _, w := range ws {
				g.specs = append(g.specs, VariantSpec{Photo: p.SHA256, Kind: k, Crop: id, Width: w, Format: f})
			}
		}

		if len(g.specs) > 0 {
			out = append(out, g)
		}
	}

	return out
}

// Expected lists every variant a photo should have.
func Expected(p Photo) []VariantSpec {
	var out []VariantSpec
	for _, g := range groups(p) {
		out = append(out, g.specs...)
	}

	return out
}

// RefFor builds the Ref a page uses to show photo p as kind k. It needs no
// files: names are derived, and the worker builds what is missing.
func RefFor(p Photo, k Kind) (Ref, error) {
	return refFor(p, k, VariantSpec.URL)
}

func refFor(p Photo, k Kind, url func(VariantSpec) string) (Ref, error) {
	for _, g := range groups(p) {
		if g.kind != k {
			continue
		}

		var ref Ref
		for _, s := range g.specs {
			ref.Variants = append(ref.Variants, Variant{Format: s.Format, Width: s.Width, URL: url(s)})
			if s.Width > ref.Width {
				ref.Width, ref.Height = s.Width, k.height(g.rect, s.Width)
			}
		}

		return ref, nil
	}

	return Ref{}, fmt.Errorf("photo %s has no %s variants: %w", p.SHA256, k, ErrNotFound)
}
