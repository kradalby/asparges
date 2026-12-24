package static

import (
	"fmt"
	"io/fs"
	"strings"

	"github.com/kradalby/kra/assets"

	"github.com/kradalby/asparges/images"
)

// photoManifest is the images package's build-time manifest in dist/. It is
// read here and not served.
const photoManifest = "photos/" + images.ManifestFile

var photos = mustPhotos(embedded, Assets)

func mustPhotos(fsys fs.FS, a *assets.Set) map[string]images.Ref {
	p, err := indexPhotos(fsys, a)
	if err != nil {
		panic("static: " + err.Error())
	}

	return p
}

// indexPhotos reads the manifest and points every variant at its hashed
// URL, so photos are cached like every other embedded file.
func indexPhotos(fsys fs.FS, a *assets.Set) (map[string]images.Ref, error) {
	b, err := fs.ReadFile(fsys, "dist/"+photoManifest)
	if err != nil {
		return nil, fmt.Errorf("dist/%s missing: run go generate ./static: %w", photoManifest, err)
	}

	refs, err := images.ParseManifest(b)
	if err != nil {
		return nil, err
	}

	for name, ref := range refs {
		for i, v := range ref.Variants {
			file, ok := strings.CutPrefix(v.URL, Prefix)

			// shortcut: Bytes copies the file only to ask whether it is
			// there; use a lookup without the copy once assets has one.
			_, embedded := a.Bytes(file)
			if !ok || !embedded {
				return nil, fmt.Errorf("photo %s: %s is not embedded", name, v.URL)
			}

			ref.Variants[i].URL = a.URL(file)
		}
	}

	return refs, nil
}

// Photo returns the embedded photo built from photos-src/<name>.jpg. Names
// are constants next to the page that shows them, so an unknown one panics.
func Photo(name string) images.Ref {
	ref, ok := photos[name]
	if !ok {
		panic("static: no embedded photo " + name)
	}

	return ref
}
