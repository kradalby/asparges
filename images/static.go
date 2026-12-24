package images

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ManifestFile is the name BuildStatic gives the manifest inside its output.
const ManifestFile = "manifest.json"

// BuildStatic runs the pipeline at build time over the masters in src: the
// photos embedded in the binary. Each master becomes the Full variants at
// out/<VariantSpec.Name>, and out/manifest.json maps the master's name (its
// file name without extension) to its Ref, with URLs below urlPrefix.
//
// Names change with the master's bytes and the pipeline version, so a file
// already in out is current and is not built again. The build owns the
// manifest, out's version folders (v1/, v2/, …), where a file the manifest
// does not name is deleted, and its work folders (.imagesbuild-*), removed
// a day after a killed build left one. The rest of out is left alone.
func BuildStatic(ctx context.Context, src, out, urlPrefix string) (map[string]Ref, error) {
	entries, err := os.ReadDir(src)
	if err != nil {
		return nil, fmt.Errorf("masters: %w", err)
	}

	// Made first, so the check below sees where it really is: a link
	// anywhere on either path must not hide the masters inside it.
	if err := os.MkdirAll(out, dirPerm); err != nil {
		return nil, fmt.Errorf("output: %w", err)
	}

	if within(src, out) {
		return nil, fmt.Errorf("masters %s are inside the output %s, which the build prunes", src, out)
	}

	// Work files beside the output, so renames stay on one filesystem; this
	// build's own, as two local generates may share the output.
	tmp, err := os.MkdirTemp(out, workPrefix)
	if err != nil {
		return nil, fmt.Errorf("output: %w", err)
	}
	defer os.RemoveAll(tmp)

	v, err := newVips(tmp)
	if err != nil {
		return nil, err
	}

	prefix := strings.TrimSuffix(urlPrefix, "/") + "/"
	refs := map[string]Ref{}
	keep := map[string]bool{ManifestFile: true}

	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}

		// It could lead into the output, which the prune below thins.
		if e.Type()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("master %s is a link: copy the file in", e.Name())
		}

		name := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		if _, dup := refs[name]; dup {
			return nil, fmt.Errorf("two masters are named %q", name)
		}

		ref, files, err := v.buildMaster(ctx, filepath.Join(src, e.Name()), out, prefix)
		if err != nil {
			return nil, fmt.Errorf("master %s: %w", e.Name(), err)
		}

		refs[name] = ref
		for _, f := range files {
			keep[f] = true
		}
	}

	b, err := json.MarshalIndent(refs, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}

	// By rename: a build killed while writing leaves the manifest before.
	if err := os.WriteFile(filepath.Join(tmp, ManifestFile), append(b, '\n'), 0o600); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}

	if err := os.Rename(filepath.Join(tmp, ManifestFile), filepath.Join(out, ManifestFile)); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}

	if err := prune(out, keep); err != nil {
		return nil, err
	}

	return refs, nil
}

// buildMaster builds the missing variants of one master and returns its Ref
// and the variant files' names below out.
func (v *vips) buildMaster(ctx context.Context, path, out, prefix string) (Ref, []string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Ref{}, nil, fmt.Errorf("read: %w", err)
	}

	sum := sha256.Sum256(b)
	// No Key: these are public whole, and a build has no data directory.
	p := Photo{SHA256: hex.EncodeToString(sum[:]), MIME: sniff(b[:min(len(b), 32)])}

	hdr, err := v.preflight(ctx, path, p.MIME)
	if err != nil {
		return Ref{}, nil, err
	}

	p.Width, p.Height = hdr.width, hdr.height

	gs := groups(p)
	if len(gs) == 0 {
		return Ref{}, nil, fmt.Errorf("%w: %dx%d", ErrTooSmall, p.Width, p.Height)
	}

	dst := func(s VariantSpec) string { return filepath.Join(out, filepath.FromSlash(s.Name())) }

	var (
		files   []string
		missing []VariantSpec
	)

	for _, s := range gs[0].specs {
		files = append(files, s.Name())
		if !exists(dst(s)) {
			missing = append(missing, s)
		}
	}

	if len(missing) > 0 {
		if err := v.build(ctx, p, path, gs[0], missing, dst); err != nil {
			return Ref{}, nil, err
		}
	}

	ref, err := refFor(p, Full, func(s VariantSpec) string { return prefix + s.Name() })

	return ref, files, err
}

// versionDir names a version folder of out as the pipeline writes it;
// workPrefix starts a build's work folder.
var versionDir = regexp.MustCompile(`^v(?:0|[1-9][0-9]*)$`)

const workPrefix = ".imagesbuild-"

// prune deletes files in out's version folders that keep (slash-separated
// names) does not list, then the folders that leaves empty, and work folders
// a killed build left. Another build's prune may get to a file first.
func prune(out string, keep map[string]bool) error {
	root, err := os.OpenRoot(out)
	if err != nil {
		return fmt.Errorf("prune: %w", err)
	}
	defer root.Close()

	var dirs []string

	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		top, _, _ := strings.Cut(name, "/")

		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			return err
		case name == ".":
			return nil
		case d.IsDir() && strings.HasPrefix(name, workPrefix):
			// A running build's work files change by the minute.
			if info, err := d.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
				_ = root.RemoveAll(name)
			}

			return fs.SkipDir
		case !versionDir.MatchString(top) || name == top && !d.IsDir():
			if d.IsDir() {
				return fs.SkipDir
			}

			return nil
		case d.IsDir():
			dirs = append(dirs, name)
			return nil
		case keep[name]:
			return nil
		}

		if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("prune %s: %w", out, err)
	}

	for i := len(dirs) - 1; i >= 0; i-- {
		_ = root.Remove(dirs[i]) // only succeeds when empty
	}

	return nil
}

// within reports whether path is dir or below it, both existing, links
// followed. Unsure is yes.
func within(path, dir string) bool {
	p, err1 := resolve(path)
	d, err2 := resolve(dir)
	if err1 != nil || err2 != nil {
		return true
	}

	rel, err := filepath.Rel(d, p)

	return err == nil && filepath.IsLocal(rel)
}

func resolve(path string) (string, error) {
	p, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}

	return filepath.Abs(p)
}

// ParseManifest reads the manifest BuildStatic wrote.
func ParseManifest(b []byte) (map[string]Ref, error) {
	var refs map[string]Ref
	if err := json.Unmarshal(b, &refs); err != nil {
		return nil, fmt.Errorf("photo manifest: %w", err)
	}

	return refs, nil
}
