package seo

import (
	"strings"

	kraseo "github.com/kradalby/kra/seo"

	"github.com/kradalby/asparges/images"
	"github.com/kradalby/asparges/site"
	"github.com/kradalby/asparges/static"
)

// Locale is the site's og:locale.
const Locale = "nb_NO"

// DefaultImage is the link preview of pages without a photo of their own.
func DefaultImage() kraseo.Image {
	return kraseo.Image{
		URL: static.Assets.URL("share.jpg"), Type: "image/jpeg", Width: 1200, Height: 630,
		Alt: about.Alt,
	}
}

// PhotoImage is p as a share image: its share crop, or for a photo too small
// for one the largest JPEG of its banner crop. ok is false when it has
// neither: the whole photo may be a portrait, which previews crop badly.
func PhotoImage(p site.Photo) (img kraseo.Image, ok bool) {
	for _, k := range []images.Kind{images.Share, images.Banner} {
		ref, err := images.RefFor(p.Image(), k)
		if err != nil {
			continue
		}

		if v, ok := largestJPEG(ref); ok {
			return kraseo.Image{URL: v.URL, Type: "image/jpeg", Width: v.Width, Height: ref.Height * v.Width / ref.Width, Alt: p.Alt}, true
		}
	}

	return kraseo.Image{}, false
}

// EventImage is the event's share image: its poster if it has one, else its
// main photo's PhotoImage. The poster is the one picture shared whole, tall
// or wide: it is made to be read whole, which a photo is not. A scraper that
// wants 1.91:1 crops a tall one to the middle. ok is false without either.
func EventImage(e site.Event) (img kraseo.Image, ok bool) {
	if p := e.Poster; p != nil {
		if ref, err := images.RefFor(p.Image(), images.Full); err == nil {
			if v, ok := largestJPEG(ref); ok {
				return kraseo.Image{URL: v.URL, Type: "image/jpeg", Width: v.Width, Height: ref.Height * v.Width / ref.Width, Alt: p.Alt}, true
			}
		}
	}

	if e.MainPhoto == nil {
		return kraseo.Image{}, false
	}

	return PhotoImage(*e.MainPhoto)
}

func largestJPEG(ref images.Ref) (images.Variant, bool) {
	var best images.Variant
	for _, v := range ref.Variants {
		if v.Format == images.JPEG && v.Width > best.Width {
			best = v
		}
	}

	return best, best.Width > 0
}

// Clip shortens plain text to at most n runes, at a word, marking the cut.
func Clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}

	cut := string(r[:n-1])
	if i := strings.LastIndexByte(cut, ' '); i > 0 {
		cut = cut[:i]
	}

	return strings.TrimRight(cut, " ,.;:–-") + "…"
}
