package images

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func loadKey(t *testing.T, root string) Key {
	t.Helper()

	k, err := LoadKey(root, slog.New(slog.DiscardHandler))
	require.NoError(t, err)

	return k
}

// A restart keeps the key; another install has its own.
func TestLoadKey(t *testing.T) {
	root := t.TempDir()

	k := loadKey(t, root)

	require.Len(t, k, keyLen)
	require.Equal(t, k, loadKey(t, root))
	require.NotEqual(t, k, loadKey(t, t.TempDir()))

	path := filepath.Join(root, KeyFile)
	require.NoError(t, os.Chmod(path, 0o660))
	loadKey(t, root)
	st, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), st.Mode().Perm())

	require.NotContains(t, fmt.Sprintf("%+v", Photo{Key: k}), string(k))
}

// The fingerprint tells two keys apart, the same key each time, and is
// neither the key nor a plain hash of it.
func TestKeyFingerprint(t *testing.T) {
	root := t.TempDir()
	k := loadKey(t, root)

	require.Equal(t, k.Fingerprint(), loadKey(t, root).Fingerprint())
	require.NotEqual(t, k.Fingerprint(), loadKey(t, t.TempDir()).Fingerprint())
	require.NotContains(t, k.Fingerprint(), string(k))

	plain := sha256.Sum256([]byte(k))
	require.NotEqual(t, hex.EncodeToString(plain[:]), k.Fingerprint())
}

// A damaged key stops the start: it would rename every picture.
func TestLoadKeyRefusesDamaged(t *testing.T) {
	good := string(loadKey(t, t.TempDir()))

	for _, b := range []string{
		"short\n",
		good + "\n" + good + "\n",
		good[:keyLen-1] + "\n",
		good + "X\n",
		" " + good + "\n",
		strings.ToLower(good) + "\n",
	} {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, KeyFile), []byte(b), 0o600))

		_, err := LoadKey(root, slog.New(slog.DiscardHandler))
		require.ErrorContains(t, err, "damaged", "%q", b)
	}
}

// A key lost beside built sizes stops the start: a new one would end every
// shared address and drop those files. Without built sizes, as on a new
// install, after a pipeline version or beside folders a removal left empty,
// a new key is made.
func TestLoadKeyRefusesMissingBesideVariants(t *testing.T) {
	root := t.TempDir()
	built := filepath.Join(root, "variants", fmt.Sprintf("v%d", PipelineVersion))
	dir := filepath.Join(built, testSHA[:2], testSHA)
	require.NoError(t, os.MkdirAll(dir, dirPerm))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "card-0123456789abcdef-480.jpg"), []byte("x"), 0o600))

	_, err := LoadKey(root, slog.New(slog.DiscardHandler))
	require.ErrorContains(t, err, "missing")
	require.NoFileExists(t, filepath.Join(root, KeyFile))

	require.NoError(t, os.RemoveAll(dir))
	loadKey(t, root)
	require.FileExists(t, filepath.Join(root, KeyFile))
	require.NoError(t, os.Remove(filepath.Join(root, KeyFile)))

	require.NoError(t, os.RemoveAll(built))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "variants", fmt.Sprintf("v%d", PipelineVersion-1), testSHA[:2]), dirPerm))
	loadKey(t, root)
	require.FileExists(t, filepath.Join(root, KeyFile))
}

// The pages show a photo as a card only. From the card's URL and the
// photo's size, the whole photo's URL is the one with this install's key,
// and no other key gives it.
func TestKeyHidesUnlinkedVariants(t *testing.T) {
	dir := t.TempDir()
	p := Photo{SHA256: testSHA, Width: 3000, Height: 2000, Key: loadKey(t, dir)}

	shown, err := RefFor(p, Card)
	require.NoError(t, err)

	spec, err := ParseURL(shown.Variants[0].URL)
	require.NoError(t, err)
	require.Equal(t, testSHA, spec.Photo)

	whole := func(k Key) string {
		q := p
		q.Key = k
		ref, err := RefFor(q, Full)
		require.NoError(t, err)

		return ref.Variants[0].URL
	}

	require.Equal(t, whole(p.Key), whole(loadKey(t, dir)), "a restart keeps the addresses")

	for _, guess := range []Key{"", loadKey(t, t.TempDir())} {
		require.NotEqual(t, whole(p.Key), whole(guess))

		// Nor any other kind's crop, though the centred one is known.
		q := p
		q.Key = guess
		mine, err := RefFor(p, Banner)
		require.NoError(t, err)
		theirs, err := RefFor(q, Banner)
		require.NoError(t, err)
		require.NotEqual(t, mine.Variants[0].URL, theirs.Variants[0].URL)
	}
}

// A new key renames every variant: the worker builds the new names and
// drops the old files.
func TestNewKeyRebuildsAndPrunes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ctx := t.Context()

	open := func(k Key) (*Store, *fakeCatalog) {
		cat := newFakeCatalog()
		s, err := New(root, cat, WithKey(k))
		require.NoError(t, err)

		return s, cat
	}

	s, cat := open("first-key-abcdefghijklmnopq")
	p := photoOf(intake(t, s, "upright.jpg"))
	p.Key = s.key
	cat.put(p)
	require.NoError(t, s.prepare(ctx, p.SHA256))
	old := Expected(p)

	s, cat = open("second-key-abcdefghijklmnop")
	p.Key = s.key
	cat.put(p)
	require.NoError(t, s.prepare(ctx, p.SHA256))

	for _, sp := range old {
		require.NoFileExists(t, s.path(sp))
	}

	for _, sp := range Expected(p) {
		require.FileExists(t, s.path(sp))
	}

	entries, err := os.ReadDir(s.photoDir(p.SHA256))
	require.NoError(t, err)
	require.Len(t, entries, len(Expected(p)))
}
