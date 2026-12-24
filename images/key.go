package images

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// KeyFile is the install's image key, in the data directory.
const KeyFile = "image.key"

// keyLen and keyAlphabet are what rand.Text gives: 128 bits, base32.
const (
	keyLen      = 26
	keyAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
)

// Key keys every variant's name (see Key.id), so no address follows from
// another without it: a photo the pages show only cropped keeps the rest of
// its frame to itself. It keys a crop, not a file: every width and format
// of one crop share its id, so one of them gives away the others, never
// another crop or the whole frame. The zero Key is for pictures public
// whole, as BuildStatic's, and for tests.
type Key string

// String keeps the key out of logs and error texts that print a Photo.
func (Key) String() string { return "[image key]" }

// id names crop r of kind of photo sha in file names. A new crop gives new
// names, so a stale picture is never served under a current URL. 64 bits:
// past guessing over HTTP.
func (k Key) id(sha string, kind Kind, r Rect) string {
	m := hmac.New(sha256.New, []byte(k))
	fmt.Fprintf(m, "%s/%s/%d,%d,%d,%d", sha, kind, r.X, r.Y, r.W, r.H)

	return hex.EncodeToString(m.Sum(nil)[:8])
}

// Fingerprint tells k from another key without giving it away: a value
// keyed with k, so it tests a guess no better than the photo addresses
// beside it already do. Its label holds no "/", so it is never an id.
func (k Key) Fingerprint() string {
	m := hmac.New(sha256.New, []byte(k))
	m.Write([]byte("image key fingerprint"))

	return hex.EncodeToString(m.Sum(nil))
}

// LoadKey reads the key in root, making one when there is none and no
// variant is built yet. A new key gives every variant a new name, so beside
// built ones it would end every address shared so far: that start fails
// instead. The caller holds root (Claim).
func LoadKey(root string, log *slog.Logger) (Key, error) {
	path := filepath.Join(root, KeyFile)

	b, err := os.ReadFile(path) //nolint:gosec // our own file
	if errors.Is(err, fs.ErrNotExist) {
		built, berr := hasFile(filepath.Join(root, "variants", fmt.Sprintf("v%d", PipelineVersion)))
		if berr != nil {
			return "", fmt.Errorf("image key: %w", berr)
		}

		if built {
			return "", fmt.Errorf("image key %s is missing beside built photo sizes: restore it from the backup, or give every photo new addresses as docs/deploy.md, Releases, says", path)
		}

		if merr := makeKey(root, path); merr != nil {
			return "", fmt.Errorf("make image key: %w", merr)
		}

		log.Warn("images: made a new image key; every photo gets new addresses and is built again", "file", path)

		b, err = os.ReadFile(path) //nolint:gosec // our own file
	}

	if err != nil {
		return "", fmt.Errorf("image key: %w", err)
	}

	// Exactly what makeKey writes: two keys run together, or a cut one, are
	// another key.
	k := strings.TrimSuffix(string(b), "\n")
	if len(k) != keyLen || strings.Trim(k, keyAlphabet) != "" {
		return "", fmt.Errorf("image key %s is damaged: restore it from the backup, or give every photo new addresses as docs/deploy.md, Releases, says", path)
	}

	// A copy or a restore may have widened it.
	if err := os.Chmod(path, 0o600); err != nil {
		return "", fmt.Errorf("image key: %w", err)
	}

	return Key(k), nil
}

// hasFile reports whether any file lies under dir: an empty folder a
// removal or a restore left names no photo address. A stray file counts as a
// built size; refusing a start beside one is the safe side.
func hasFile(dir string) (bool, error) {
	found := false
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if !d.IsDir() {
			found = true
			return fs.SkipAll
		}

		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	return found, err
}

// HasOriginals reports whether root holds an uploaded photo.
func HasOriginals(root string) (bool, error) {
	return hasFile(filepath.Join(root, "originals"))
}

// makeKey writes a key in full beside path, then moves it there: a crash
// leaves no half key. The caller holds the data directory (Claim), so no
// other start makes one meanwhile.
func makeKey(root, path string) error {
	tmp := filepath.Join(root, "tmp")
	if err := os.MkdirAll(tmp, dirPerm); err != nil {
		return err
	}

	f, err := os.CreateTemp(tmp, "key-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())

	_, err = f.WriteString(rand.Text() + "\n")
	if err == nil {
		err = f.Sync()
	}

	if cerr := f.Close(); err == nil {
		err = cerr
	}

	if err != nil {
		return err
	}

	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}

	return syncDir(root)
}
