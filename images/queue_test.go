package images

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQueueOrder(t *testing.T) {
	s := newTestStore(t, newFakeCatalog())

	// Start-up's backlog is waiting. What someone asks for goes ahead of it,
	// in the order asked; asking again keeps the place, and asking for a
	// photo of the backlog takes it out of there.
	s.push("a", false)
	s.push("b", false)
	s.Enqueue("c")
	s.Enqueue("d")
	s.Enqueue("c")
	s.push("a", false)
	s.Enqueue("b")

	var got []string
	for {
		sha, ok := s.next()
		if !ok {
			break
		}

		got = append(got, sha)
	}

	require.Equal(t, []string{"c", "d", "b", "a"}, got)

	// Asked after the front was taken: still ahead of the backlog.
	s.push("x", false)
	s.Enqueue("y")
	sha, _ := s.next()
	require.Equal(t, "y", sha)
}

// A crop saved while the worker goes through start-up's backlog is built
// after the group in hand; the photo it interrupted carries on next.
func TestCropChangeOvertakesBacklog(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)
	ctx := t.Context()

	x := photoOf(intake(t, s, "upright.jpg"))
	y := photoOf(intake(t, s, "p3.jpg"))
	p := photoOf(intake(t, s, "orient6.jpg"))

	for _, ph := range []Photo{x, y, p} {
		cat.put(ph)
	}

	require.NoError(t, s.prepare(ctx, p.SHA256))
	s.push(x.SHA256, false)
	s.push(y.SHA256, false)

	// The admin recrops p as the worker starts on x.
	cat.onPhoto = func(string) {
		p.Crops = map[Kind]Rect{Card: {X: 0, Y: 0, W: 480, H: 600}}
		cat.put(p)
		s.Enqueue(p.SHA256)
	}

	state := func(sha string) State {
		st := statusOf(t, s, sha)

		return st.State
	}

	built := func(sha string) int {
		st := statusOf(t, s, sha)

		return st.Ready
	}

	require.True(t, s.step(ctx))
	require.Equal(t, len(groups(x)[0].specs), built(x.SHA256), "x stops after its first group")
	require.Equal(t, StateQueued, state(x.SHA256))
	require.Equal(t, StateQueued, state(p.SHA256))

	require.True(t, s.step(ctx))
	require.Equal(t, StateReady, state(p.SHA256), "the crop goes next")
	require.Equal(t, StateQueued, state(x.SHA256))

	require.True(t, s.step(ctx))
	require.Equal(t, StateReady, state(x.SHA256), "then x, ahead of the backlog")
	require.Equal(t, StateQueued, state(y.SHA256))

	require.True(t, s.step(ctx))
	require.Equal(t, StateReady, state(y.SHA256))
	require.False(t, s.step(ctx))
}

func TestStatus(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)
	ctx := t.Context()

	o := intake(t, s, "upright.jpg")
	p := photoOf(o)
	cat.put(p)
	s.Enqueue(p.SHA256)

	st := statusOf(t, s, p.SHA256)
	require.Equal(t, Status{
		State: StateQueued, Ready: 2, Total: len(Expected(p)),
		Preview: o.Preview, Width: 1200, Height: 800,
	}, st)

	// A restore that lost the thumb: not ready for the admin's lists.
	th, ok := thumbSpec(p)
	require.True(t, ok)
	thumb, err := os.ReadFile(s.path(th))
	require.NoError(t, err)
	require.NoError(t, os.Remove(s.path(th)))
	require.Empty(t, statusOf(t, s, p.SHA256).Preview)
	require.NoError(t, os.WriteFile(s.path(th), thumb, 0o600))

	// The worker's view while it builds.
	cat.onPhoto = func(string) {
		st := statusOf(t, s, p.SHA256)
		require.Equal(t, StatePreparing, st.State)
	}

	require.True(t, s.step(ctx))

	st = statusOf(t, s, p.SHA256)
	require.Equal(t, StateReady, st.State)
	require.Equal(t, st.Total, st.Ready)

	// A crop change: only the card is rebuilt, and status says so.
	p.Crops = map[Kind]Rect{Card: {X: 0, Y: 0, W: 480, H: 600}}
	cat.put(p)
	s.Enqueue(p.SHA256)

	st = statusOf(t, s, p.SHA256)
	require.Equal(t, StateQueued, st.State)
	require.Equal(t, st.Total-3, st.Ready)

	before := s.builds.Load()
	require.True(t, s.step(ctx))
	require.Equal(t, before+1, s.builds.Load())
}

// A failed photo stays failed, with its reason, until someone asks again;
// then it is queued, and ready once the cause is gone.
func TestStatusFailed(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)
	ctx := t.Context()

	// A damaged original that skipped Intake, as a bad restore would leave.
	b, err := os.ReadFile(fixture(t, "truncated.jpg"))
	require.NoError(t, err)

	p := Photo{SHA256: testSHA, MIME: "image/jpeg", Width: 1200, Height: 800}
	orig := s.originalPath(p.SHA256, p.MIME)
	require.NoError(t, os.MkdirAll(filepath.Dir(orig), dirPerm))
	require.NoError(t, os.WriteFile(orig, b, 0o600))
	cat.put(p)

	status := func() Status {
		st := statusOf(t, s, p.SHA256)

		return st
	}

	s.Enqueue(p.SHA256)
	require.True(t, s.step(ctx))
	require.Equal(t, StateFailed, status().State)
	require.Equal(t, ReasonDamaged, status().Reason)
	require.Empty(t, status().Preview)

	// Other work comes and goes; the failure stays.
	other := photoOf(intake(t, s, "upright.jpg"))
	cat.put(other)
	s.Enqueue(other.SHA256)
	require.True(t, s.step(ctx))
	require.Equal(t, StateFailed, status().State)

	// Gone: a restore is the only fix.
	require.NoError(t, os.Remove(orig))
	s.Enqueue(p.SHA256)
	require.Equal(t, StateQueued, status().State)
	require.True(t, s.step(ctx))
	require.Equal(t, ReasonMissingOriginal, status().Reason)

	// Restored: the next try succeeds.
	good, err := os.ReadFile(fixture(t, "upright.jpg"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(orig, good, 0o600))
	s.Enqueue(p.SHA256)
	require.True(t, s.step(ctx))
	require.Equal(t, StateReady, status().State)
}

// Files missing that nothing is building is offered for a retry, whatever
// removed them.
func TestStatusMissingIsFailed(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)

	p := photoOf(intake(t, s, "upright.jpg"))
	cat.put(p)

	st := statusOf(t, s, p.SHA256)
	require.Equal(t, StateFailed, st.State)
	require.Equal(t, ReasonInternal, st.Reason)
}

// Before Run has queued every photo, files missing after a restore are
// about to be built: the admin keeps waiting instead of offering a retry.
func TestStatusBeforeTheScan(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)
	s.scanned = false

	p := photoOf(intake(t, s, "upright.jpg"))
	cat.put(p)
	require.Equal(t, StateQueued, statusOf(t, s, p.SHA256).State)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- s.Run(ctx) }()

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		assert.Equal(c, StateReady, statusOf(c, s, p.SHA256).State)
	}, time.Minute, 50*time.Millisecond)

	cancel()
	require.NoError(t, <-done)
}

// A panic while preparing one photo fails that photo; the worker goes on
// with the next.
func TestPanicFailsOnlyItsPhoto(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)
	ctx := t.Context()

	bad := photoOf(intake(t, s, "upright.jpg"))
	good := photoOf(intake(t, s, "p3.jpg"))
	cat.put(bad)
	cat.put(good)

	cat.onPhoto = func(string) { panic("a bug") }

	s.Enqueue(bad.SHA256)
	s.Enqueue(good.SHA256)
	require.True(t, s.step(ctx))

	st := statusOf(t, s, bad.SHA256)
	require.Equal(t, StateFailed, st.State)
	require.Equal(t, ReasonInternal, st.Reason)

	require.True(t, s.step(ctx))

	st = statusOf(t, s, good.SHA256)
	require.Equal(t, StateReady, st.State)
}

// A build stopped by shutdown is no failure: not logged as one, and not
// remembered against the photo.
func TestStoppedIsNoFailure(t *testing.T) {
	logs := &bytes.Buffer{}
	cat := newFakeCatalog()
	s := newTestStore(t, cat, WithLogger(slog.New(slog.NewTextHandler(logs, nil))))
	p := photoOf(intake(t, s, "upright.jpg"))
	cat.put(p)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.Enqueue(p.SHA256)
	require.True(t, s.step(ctx))
	require.Empty(t, s.failed)
	require.NotContains(t, logs.String(), "level=ERROR")

	s.Enqueue(p.SHA256)
	require.True(t, s.step(t.Context()))

	st := statusOf(t, s, p.SHA256)
	require.Equal(t, StateReady, st.State)
}

// The original is probed once per photo, not once per group.
func TestPrepareProbesOnce(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)

	p := photoOf(intake(t, s, "upright.jpg"))
	p.Crops[Banner] = Rect{X: 0, Y: 62, W: 1200, H: 675}
	cat.put(p)

	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	script := filepath.Join(dir, "vipsheader")
	require.NoError(t, os.WriteFile(script, fmt.Appendf(nil,
		"#!/bin/sh\necho \"$@\" >> %s\nexec %s \"$@\"\n", calls, s.vips.header), 0o700)) //nolint:gosec // a test's own script
	s.vips.header = script

	require.NoError(t, s.prepare(t.Context(), p.SHA256))
	require.Equal(t, int64(4), s.builds.Load(), "the intake, then full, card and banner")

	b, err := os.ReadFile(calls)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(b), "vips-loader"))
}

func TestRejectsReplacedOriginal(t *testing.T) {
	cat := newFakeCatalog()
	s := newTestStore(t, cat)
	p := photoOf(intake(t, s, "upright.jpg"))
	// The catalogue remembers another size: the crop would land elsewhere.
	p.Width, p.Height = 1600, 1000
	cat.put(p)

	require.ErrorContains(t, s.prepare(t.Context(), p.SHA256), "the catalogue says 1600x1000")
}

func TestRun(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)

	// Known before a restart: Run finds it again.
	old := photoOf(intake(t, s, "orient6.jpg"))
	cat.put(old)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- s.Run(ctx) }()

	o := intake(t, s, "upright.jpg")
	p := photoOf(o)
	share, err := DefaultCrop(Share, o.Width, o.Height)
	require.NoError(t, err)

	p.Crops[Share] = share
	cat.put(p)
	s.Enqueue(p.SHA256)
	s.Enqueue(p.SHA256)

	for _, sha := range []string{p.SHA256, old.SHA256} {
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			st := statusOf(c, s, sha)
			assert.Equal(c, StateReady, st.State)
		}, time.Minute, 50*time.Millisecond)
	}

	cancel()
	require.NoError(t, <-done)
}

// A catalogue that fails at start is asked again: the photos it lists are
// built.
func TestRunRetriesTheCatalogue(t *testing.T) {
	t.Parallel()
	cat := &failingOnce{fakeCatalog: newFakeCatalog()}
	s := newTestStore(t, cat)

	p := photoOf(intake(t, s, "upright.jpg"))
	cat.put(p)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- s.Run(ctx) }()

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		st := statusOf(c, s, p.SHA256)
		assert.Equal(c, StateReady, st.State)
	}, time.Minute, 50*time.Millisecond)

	cancel()
	require.NoError(t, <-done)
	require.True(t, cat.failed.Load())
}

// failingOnce fails its first Photos, as a database busy at start would.
type failingOnce struct {
	*fakeCatalog

	failed atomic.Bool
}

func (c *failingOnce) Photos(ctx context.Context) ([]Photo, error) {
	if c.failed.CompareAndSwap(false, true) {
		return nil, errors.New("database is locked")
	}

	return c.fakeCatalog.Photos(ctx)
}

// A crop change leaves the new crop's files and none of the old's.
func TestPruneOldCrop(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)
	ctx := t.Context()

	p := photoOf(intake(t, s, "upright.jpg"))
	cat.put(p)
	require.NoError(t, s.prepare(ctx, p.SHA256))

	old := Expected(p)
	p.Crops = map[Kind]Rect{Card: {X: 0, Y: 0, W: 480, H: 600}}
	cat.put(p)
	require.NoError(t, s.prepare(ctx, p.SHA256))

	want := make([]string, 0, len(Expected(p)))
	for _, sp := range Expected(p) {
		want = append(want, sp.file())
	}

	entries, err := os.ReadDir(s.photoDir(p.SHA256))
	require.NoError(t, err)

	got := make([]string, 0, len(entries))
	for _, e := range entries {
		got = append(got, e.Name())
	}

	require.ElementsMatch(t, want, got)
	require.NotEqual(t, Expected(p), old)
}

// A crop put back while the new crop's job runs keeps its files: a page
// rendered since links them.
func TestCropPutBackKeepsItsFiles(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)
	ctx := t.Context()

	a := photoOf(intake(t, s, "upright.jpg"))
	cat.put(a)
	require.NoError(t, s.prepare(ctx, a.SHA256))

	b := a
	b.Crops = map[Kind]Rect{Card: {X: 0, Y: 0, W: 480, H: 600}}
	cat.put(b)
	// The job reads b; the admin puts a back.
	cat.onPhoto = func(string) { cat.put(a) }
	require.NoError(t, s.prepare(ctx, a.SHA256))

	for _, sp := range Expected(a) {
		require.FileExists(t, s.path(sp))
	}

	entries, err := os.ReadDir(s.photoDir(a.SHA256))
	require.NoError(t, err)
	require.Len(t, entries, len(Expected(a)), "b's files are gone")
}

// A deleted photo loses every file: variants and original.
func TestForgetDeletedPhoto(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)
	ctx := t.Context()

	p := photoOf(intake(t, s, "upright.jpg"))
	cat.put(p)
	require.NoError(t, s.prepare(ctx, p.SHA256))

	cat.remove(p.SHA256)
	s.Enqueue(p.SHA256)

	before := s.builds.Load()
	require.True(t, s.step(ctx))
	require.Equal(t, before, s.builds.Load(), "nothing built for it")

	require.NoDirExists(t, s.photoDir(p.SHA256))
	require.NoFileExists(t, s.originalPath(p.SHA256, p.MIME))
	require.Equal(t, []string{p.SHA256}, cat.forgotten, "the catalogue hears the files are gone")

	for _, d := range []string{"originals", fmt.Sprintf("variants/v%d", PipelineVersion)} {
		entries, err := os.ReadDir(filepath.Join(s.root, d))
		require.NoError(t, err)
		require.Empty(t, entries, d)
	}
}

// Uploaded and deleted before the worker got to it: still forgotten whole.
func TestForgetQuickDelete(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)

	p := photoOf(intake(t, s, "upright.jpg"))
	cat.put(p)
	s.Enqueue(p.SHA256) // the upload's Changed
	cat.remove(p.SHA256)
	s.Enqueue(p.SHA256) // the delete's

	require.True(t, s.step(t.Context()))
	require.NoFileExists(t, s.originalPath(p.SHA256, p.MIME))
	require.NoDirExists(t, s.photoDir(p.SHA256))
}

// A deleted photo uploaded again, its new row written, before the worker
// got to the delete: nothing is removed.
func TestForgetSparesReupload(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)
	ctx := t.Context()

	p := photoOf(intake(t, s, "upright.jpg"))
	cat.put(p)
	require.NoError(t, s.prepare(ctx, p.SHA256))

	cat.remove(p.SHA256)
	s.Enqueue(p.SHA256)
	intakeAs(t, s, "upright.jpg", func(Original) error { cat.put(p); return nil })
	s.Enqueue(p.SHA256)
	require.True(t, s.step(ctx))
	require.FileExists(t, s.originalPath(p.SHA256, p.MIME))
	require.FileExists(t, s.path(Expected(p)[0]))

	// A later delete removes it as usual.
	cat.remove(p.SHA256)
	require.NoError(t, s.prepare(ctx, p.SHA256))
	require.NoFileExists(t, s.originalPath(p.SHA256, p.MIME))
}

// The worker has found the row gone when the same bytes come back, row and
// all: it keeps them.
func TestForgetSparesReuploadAfterLookup(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)
	ctx := t.Context()

	p := photoOf(intake(t, s, "upright.jpg"))
	cat.put(p)
	require.NoError(t, s.prepare(ctx, p.SHA256))

	cat.remove(p.SHA256)
	s.Enqueue(p.SHA256)

	cat.onPhoto = func(string) {
		intakeAs(t, s, "upright.jpg", func(Original) error { cat.put(p); return nil })
		s.Enqueue(p.SHA256)
	}

	require.True(t, s.step(ctx))
	require.FileExists(t, s.originalPath(p.SHA256, p.MIME))
	require.FileExists(t, s.path(Expected(p)[0]))
}

// A delete, from another tab or the sweep, while the same bytes are being
// uploaded: the upload keeps its files for the row it is writing.
func TestForgetSparesUploadInFlight(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)
	ctx := t.Context()

	p := photoOf(intake(t, s, "upright.jpg"))
	cat.put(p)
	require.NoError(t, s.prepare(ctx, p.SHA256))

	intakeAs(t, s, "upright.jpg", func(Original) error {
		cat.remove(p.SHA256)
		s.Enqueue(p.SHA256)
		require.True(t, s.step(ctx))

		cat.put(p)

		return nil
	})

	require.FileExists(t, s.originalPath(p.SHA256, p.MIME))

	s.Enqueue(p.SHA256)
	require.True(t, s.step(ctx))

	st := statusOf(t, s, p.SHA256)
	require.Equal(t, StateReady, st.State)
}

// An upload whose row write fails, or is cut off, leaves no files: nothing
// would ever name them again.
func TestForgetUploadWithoutRow(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)

	f, err := os.Open(fixture(t, "upright.jpg"))
	require.NoError(t, err)
	defer f.Close()

	_, err = s.Intake(t.Context(), f, func(Original) error { return context.Canceled })
	require.ErrorIs(t, err, context.Canceled)

	require.True(t, s.step(t.Context()))

	for _, d := range []string{"originals", fmt.Sprintf("variants/v%d", PipelineVersion)} {
		entries, err := os.ReadDir(filepath.Join(s.root, d))
		require.NoError(t, err)
		require.Empty(t, entries, d)
	}
}

// A forget of the same bytes while an upload writes its marker keeps the
// marker: a crash before the row leaves the files with their record.
func TestForgetKeepsAnUploadsMarker(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)
	ctx := t.Context()

	cat.onStoring = func(sha string) { require.NoError(t, s.forget(ctx, sha)) }

	f, err := os.Open(fixture(t, "upright.jpg"))
	require.NoError(t, err)
	defer f.Close()

	crash := errors.New("crash")
	_, err = s.Intake(ctx, f, func(Original) error { return crash })
	require.ErrorIs(t, err, crash)

	require.Empty(t, cat.forgotten)

	matches, err := filepath.Glob(filepath.Join(s.root, "originals", "*", "*"))
	require.NoError(t, err)
	require.Len(t, matches, 1)
}

// A start with a database that does not know the originals on disk (a bad
// restore) touches none of them.
func TestRunLeavesUnknownOriginals(t *testing.T) {
	t.Parallel()
	cat := newFakeCatalog()
	s := newTestStore(t, cat)

	unknown := intake(t, s, "upright.jpg")
	known := photoOf(intake(t, s, "p3.jpg"))
	cat.put(known)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- s.Run(ctx) }()

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		st := statusOf(c, s, known.SHA256)
		assert.Equal(c, StateReady, st.State)
	}, time.Minute, 50*time.Millisecond)

	cancel()
	require.NoError(t, <-done)
	require.FileExists(t, s.originalPath(unknown.SHA256, unknown.MIME))
	pv, _ := previewSpec(photoOf(unknown))
	require.FileExists(t, s.path(pv), "nor its variants")
}

func TestPrepareRejectsBadNames(t *testing.T) {
	t.Parallel()
	s := newTestStore(t, newFakeCatalog())

	require.Error(t, s.prepare(t.Context(), "../../etc"))
	require.Zero(t, s.builds.Load())
}

func TestAdminURLs(t *testing.T) {
	p := Photo{SHA256: testSHA, MIME: "image/jpeg", Width: 3000, Height: 2000}
	require.Equal(t, fmt.Sprintf("/img/v%d/%s/full-%s-1200.jpg", PipelineVersion, testSHA, p.Key.id(testSHA, Full, Rect{W: 3000, H: 2000})), PreviewURL(p))
	require.Equal(t, fmt.Sprintf("/img/v%d/%s/full-%s-480.jpg", PipelineVersion, testSHA, p.Key.id(testSHA, Full, Rect{W: 3000, H: 2000})), ThumbURL(p))

	// Too thin for rows at 480 or 800: the thumb is the narrowest JPEG built.
	thin := Photo{SHA256: testSHA, MIME: "image/jpeg", Width: 1900, Height: 1}
	require.NotEmpty(t, PreviewURL(thin))
	require.Equal(t, PreviewURL(thin), ThumbURL(thin))

	bad := Photo{SHA256: "nope", Width: 3000, Height: 2000}
	require.Empty(t, PreviewURL(bad))
	require.Empty(t, ThumbURL(bad))
}
