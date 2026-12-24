package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tailscale/squibble"

	"github.com/kradalby/asparges/db/dbsqlc"
)

func openTest(t *testing.T) *DB {
	t.Helper()

	d, err := Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.Close() })

	return d
}

func draft(year int64, slug string) dbsqlc.CreateEventParams {
	return dbsqlc.CreateEventParams{
		Year:      sql.NullInt64{Int64: year, Valid: year != 0},
		Slug:      slug,
		Title:     "Julemarked",
		Status:    "draft",
		CreatedAt: 1,
		UpdatedAt: 1,
	}
}

func photo(sha byte) dbsqlc.CreatePhotoParams {
	return dbsqlc.CreatePhotoParams{
		Sha256: strings.Repeat(string("0123456789abcdef"[sha%16]), 64),
		Mime:   "image/jpeg",
		Width:  4000,
		Height: 3000,
	}
}

func TestOpenTwice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")

	d, err := Open(t.Context(), path)
	require.NoError(t, err)
	require.NoError(t, d.Close())

	d, err = Open(t.Context(), path)
	require.NoError(t, err, "reopening an up-to-date database must not migrate")
	require.NoError(t, d.Close())
}

// Live databases hold this schema and refuse to open with another: a change
// needs an update rule from this digest in db.go before it is pinned here.
func TestSchemaDigest(t *testing.T) {
	got, err := squibble.SQLDigest(dbSchema)
	require.NoError(t, err)
	require.Equal(t, "a4115cf1af46d882b9b43947c40a7723f38408e9aa4a8320eb9dd5329de21771", got)
}

// A commit is on disk when it returns: the photo store removes and places
// files on its word.
func TestCommitsAreDurable(t *testing.T) {
	d := openTest(t)

	var sync int
	// The pragma is outside sqlc; raw SQL in a test is the exception.
	require.NoError(t, d.sql.QueryRowContext(t.Context(), "PRAGMA synchronous").Scan(&sync))
	require.Equal(t, 2, sync, "FULL")
}

func TestSettingKeepsFirstValue(t *testing.T) {
	q := openTest(t).Queries()

	require.NoError(t, q.InsertSettingIfMissing(t.Context(), dbsqlc.InsertSettingIfMissingParams{Name: "k", Value: "first"}))
	require.NoError(t, q.InsertSettingIfMissing(t.Context(), dbsqlc.InsertSettingIfMissingParams{Name: "k", Value: "second"}))

	v, err := q.GetSetting(t.Context(), "k")
	require.NoError(t, err)
	require.Equal(t, "first", v)
}

// A probe that meets another connection's lock (litestream's, a backup's)
// waits for it, rather than calling the database not this site's.
func TestMadeWaitsForALock(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "test.db")

	d, err := Open(ctx, path)
	require.NoError(t, err)
	require.NoError(t, d.Close())

	w, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	conn, err := w.Conn(ctx)
	require.NoError(t, err)
	// In rollback mode an exclusive lock keeps every reader out.
	_, err = conn.ExecContext(ctx, "PRAGMA journal_mode=DELETE; BEGIN EXCLUSIVE")
	require.NoError(t, err)
	time.AfterFunc(200*time.Millisecond, func() {
		_, _ = conn.ExecContext(ctx, "COMMIT")
		_ = conn.Close()
	})

	require.NoError(t, Made(ctx, path))
}

// The litestream tables appear in a replicated database at runtime; squibble
// must not treat them as drift.
func TestOpenIgnoresLitestreamTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")

	d, err := Open(t.Context(), path)
	require.NoError(t, err)
	// The schema catalog is outside sqlc; raw SQL in a test is the exception.
	_, err = d.sql.ExecContext(t.Context(), "CREATE TABLE _litestream_seq (id INTEGER PRIMARY KEY, seq INTEGER)")
	require.NoError(t, err)
	require.NoError(t, d.Close())

	d, err = Open(t.Context(), path)
	require.NoError(t, err)
	require.NoError(t, d.Close())
}

func TestSlugUniquePerYear(t *testing.T) {
	d := openTest(t)
	q := d.Queries()
	ctx := t.Context()

	_, err := q.CreateEvent(ctx, draft(2026, "julemarked"))
	require.NoError(t, err)

	_, err = q.CreateEvent(ctx, draft(2027, "julemarked"))
	require.NoError(t, err, "same slug in another year")

	_, err = q.CreateEvent(ctx, draft(0, "julemarked"))
	require.NoError(t, err, "undated draft")
	_, err = q.CreateEvent(ctx, draft(0, "julemarked"))
	require.NoError(t, err, "two undated drafts")

	_, err = q.CreateEvent(ctx, draft(2026, ""))
	require.NoError(t, err)
	_, err = q.CreateEvent(ctx, draft(2026, ""))
	require.NoError(t, err, "two untitled drafts")

	_, err = q.CreateEvent(ctx, draft(2026, "julemarked"))
	require.True(t, IsUniqueViolation(err), "got %v", err)
}

func TestEventChecks(t *testing.T) {
	tests := []struct {
		name string
		mod  func(*dbsqlc.CreateEventParams)
	}{
		{"uppercase slug", func(p *dbsqlc.CreateEventParams) { p.Slug = "Julemarked" }},
		{"non-ascii slug", func(p *dbsqlc.CreateEventParams) { p.Slug = "vårkonsert" }},
		{"bad date", func(p *dbsqlc.CreateEventParams) { p.StartDate = "2026-02-30" }},
		{"loose date", func(p *dbsqlc.CreateEventParams) { p.StartDate = "2026-2-3" }},
		{"loose time", func(p *dbsqlc.CreateEventParams) { p.StartTime = "ca. 15:00" }},
		{"hour 24", func(p *dbsqlc.CreateEventParams) { p.StartTime = "24:00" }},
		{"end before start", func(p *dbsqlc.CreateEventParams) {
			p.StartDate, p.EndDate = "2026-11-14", "2026-11-13"
		}},
		{"unknown status", func(p *dbsqlc.CreateEventParams) { p.Status = "hidden" }},
		{"published without date", func(p *dbsqlc.CreateEventParams) {
			p.Status = "published"
			p.PublishedAt = sql.NullInt64{Int64: 1, Valid: true}
		}},
		{"published without published_at", func(p *dbsqlc.CreateEventParams) {
			p.Status = "published"
			p.StartDate = "2026-11-14"
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openTest(t)
			p := draft(2026, "julemarked")
			tt.mod(&p)
			_, err := d.Queries().CreateEvent(t.Context(), p)
			require.ErrorContains(t, err, "CHECK constraint failed")
		})
	}
}

func TestPhotoInUseCannotBeDeleted(t *testing.T) {
	d := openTest(t)
	q := d.Queries()
	ctx := t.Context()

	eventID, err := q.CreateEvent(ctx, draft(2026, "julemarked"))
	require.NoError(t, err)
	used, err := q.CreatePhoto(ctx, photo(1))
	require.NoError(t, err)
	inGallery, err := q.CreatePhoto(ctx, photo(2))
	require.NoError(t, err)
	free, err := q.CreatePhoto(ctx, photo(3))
	require.NoError(t, err)

	require.NoError(t, q.InsertEventPhoto(ctx, dbsqlc.InsertEventPhotoParams{EventID: eventID, PhotoID: used, Role: "main"}))
	require.NoError(t, q.InsertGalleryPhoto(ctx, dbsqlc.InsertGalleryPhotoParams{PhotoID: inGallery}))

	_, err = q.DeletePhoto(ctx, used)
	require.True(t, IsForeignKeyViolation(err), "event photo: got %v", err)
	_, err = q.DeletePhoto(ctx, inGallery)
	require.True(t, IsForeignKeyViolation(err), "gallery photo: got %v", err)

	n, err := q.DeletePhoto(ctx, free)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)

	// Deleting the event releases its photo.
	_, err = q.DeleteEvent(ctx, eventID)
	require.NoError(t, err)
	_, err = q.DeletePhoto(ctx, used)
	require.NoError(t, err)
}

func TestEventPhotoInvariants(t *testing.T) {
	d := openTest(t)
	q := d.Queries()
	ctx := t.Context()

	eventID, err := q.CreateEvent(ctx, draft(2026, "julemarked"))
	require.NoError(t, err)
	a, err := q.CreatePhoto(ctx, photo(1))
	require.NoError(t, err)
	b, err := q.CreatePhoto(ctx, photo(2))
	require.NoError(t, err)

	require.NoError(t, q.InsertEventPhoto(ctx, dbsqlc.InsertEventPhotoParams{EventID: eventID, PhotoID: a, Role: "main"}))

	err = q.InsertEventPhoto(ctx, dbsqlc.InsertEventPhotoParams{EventID: eventID, PhotoID: b, Role: "main", Position: 1})
	require.True(t, IsUniqueViolation(err), "second main photo: got %v", err)

	err = q.InsertEventPhoto(ctx, dbsqlc.InsertEventPhotoParams{EventID: eventID, PhotoID: b, Role: "extra", Position: 0})
	require.True(t, IsUniqueViolation(err), "duplicate position: got %v", err)

	err = q.InsertEventPhoto(ctx, dbsqlc.InsertEventPhotoParams{EventID: eventID, PhotoID: 999, Role: "extra", Position: 1})
	require.True(t, IsForeignKeyViolation(err), "missing photo: got %v", err)

	require.NoError(t, q.InsertEventPhoto(ctx, dbsqlc.InsertEventPhotoParams{EventID: eventID, PhotoID: b, Role: "poster", Position: 1}))

	c, err := q.CreatePhoto(ctx, photo(3))
	require.NoError(t, err)
	err = q.InsertEventPhoto(ctx, dbsqlc.InsertEventPhotoParams{EventID: eventID, PhotoID: c, Role: "poster", Position: 2})
	require.True(t, IsUniqueViolation(err), "second poster: got %v", err)
}

func TestCreatePhotoIsOnePerSha(t *testing.T) {
	d := openTest(t)
	q := d.Queries()

	_, err := q.CreatePhoto(t.Context(), photo(1))
	require.NoError(t, err)

	_, err = q.CreatePhoto(t.Context(), photo(1))
	require.True(t, IsUniqueViolation(err), "same sha256 twice: got %v", err)
}

func TestCropKinds(t *testing.T) {
	d := openTest(t)
	q := d.Queries()

	id, err := q.CreatePhoto(t.Context(), photo(1))
	require.NoError(t, err)

	for _, kind := range []string{"card", "banner", "share"} {
		require.NoError(t, q.UpsertPhotoCrop(t.Context(), dbsqlc.UpsertPhotoCropParams{PhotoID: id, Kind: kind, W: 10, H: 10}))
	}

	err = q.UpsertPhotoCrop(t.Context(), dbsqlc.UpsertPhotoCropParams{PhotoID: id, Kind: "full", W: 10, H: 10})
	require.ErrorContains(t, err, "CHECK constraint failed")

	require.NoError(t, q.UpsertPhotoCrop(t.Context(), dbsqlc.UpsertPhotoCropParams{PhotoID: id, Kind: "card", X: 5, W: 20, H: 25}))
	crops, err := q.ListPhotoCrops(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, crops, 3)
	require.Equal(t, dbsqlc.PhotoCrop{PhotoID: id, Kind: "card", X: 5, W: 20, H: 25}, crops[1])
}

func TestPhotographers(t *testing.T) {
	d := openTest(t)
	q := d.Queries()
	ctx := t.Context()

	anita := dbsqlc.CreatePhotographerParams{Name: "Anita Saga", NameKey: "anita saga"}
	id, err := q.CreatePhotographer(ctx, anita)
	require.NoError(t, err)

	_, err = q.CreatePhotographer(ctx, dbsqlc.CreatePhotographerParams{Name: "ANITA SAGA", NameKey: "anita saga"})
	require.True(t, IsUniqueViolation(err), "same key: got %v", err)

	for _, p := range []dbsqlc.CreatePhotographerParams{
		{Name: "", NameKey: "x"},
		{Name: " Lucky", NameKey: "lucky"},
		{Name: "Lucky", NameKey: ""},
		{Name: "Lucky", NameKey: "lucky", Url: "javascript:alert(1)"},
		{Name: "Lucky", NameKey: "lucky", Url: "https://"},
	} {
		_, err := q.CreatePhotographer(ctx, p)
		require.ErrorContains(t, err, "CHECK constraint failed", "%+v", p)
	}

	_, err = q.CreatePhotographer(ctx, dbsqlc.CreatePhotographerParams{Name: "Lucky", NameKey: "lucky", Url: "HTTPS://lucky.example"})
	require.NoError(t, err, "scheme case does not matter")

	p := photo(1)
	p.PhotographerID = sql.NullInt64{Int64: id, Valid: true}
	photoID, err := q.CreatePhoto(ctx, p)
	require.NoError(t, err)

	_, err = q.DeletePhotographer(ctx, id)
	require.True(t, IsForeignKeyViolation(err), "credited photographer: got %v", err)

	p = photo(2)
	p.PhotographerID = sql.NullInt64{Int64: 999, Valid: true}
	_, err = q.CreatePhoto(ctx, p)
	require.True(t, IsForeignKeyViolation(err), "missing photographer: got %v", err)

	_, err = q.DeletePhoto(ctx, photoID)
	require.NoError(t, err)
	n, err := q.DeletePhotographer(ctx, id)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

// A stale screen that names a deleted row must not reach a newer one.
func TestIDsAreNotReused(t *testing.T) {
	q := openTest(t).Queries()
	ctx := t.Context()

	e, err := q.CreateEvent(ctx, draft(0, ""))
	require.NoError(t, err)
	_, err = q.DeleteEvent(ctx, e)
	require.NoError(t, err)
	again, err := q.CreateEvent(ctx, draft(0, ""))
	require.NoError(t, err)
	require.Greater(t, again, e)

	p, err := q.CreatePhoto(ctx, photo(1))
	require.NoError(t, err)
	_, err = q.DeletePhoto(ctx, p)
	require.NoError(t, err)
	p2, err := q.CreatePhoto(ctx, photo(2))
	require.NoError(t, err)
	require.Greater(t, p2, p)
}

// Every way a photo row goes records it, in the same transaction, until
// the photo store has removed its files; uploaded again, it is no longer
// deleted.
func TestDeletedPhotosAreRecorded(t *testing.T) {
	d := openTest(t)
	q := d.Queries()
	ctx := t.Context()

	removed, err := q.CreatePhoto(ctx, photo(1))
	require.NoError(t, err)
	inGallery, err := q.CreatePhoto(ctx, photo(2))
	require.NoError(t, err)
	require.NoError(t, q.InsertGalleryPhoto(ctx, dbsqlc.InsertGalleryPhotoParams{PhotoID: inGallery}))
	_, err = q.CreatePhoto(ctx, photo(3))
	require.NoError(t, err)

	_, err = q.DeletePhoto(ctx, removed)
	require.NoError(t, err)

	gone, err := q.DeleteUnusedPhotos(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, []string{photo(3).Sha256}, gone)

	deleted, err := q.ListDeletedPhotos(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{photo(1).Sha256, photo(3).Sha256}, deleted)

	// A delete that rolls back records nothing.
	boom := errors.New("boom")
	require.ErrorIs(t, d.InTx(ctx, func(q *dbsqlc.Queries) error {
		_, err := q.DeleteGalleryPhoto(ctx, inGallery)
		require.NoError(t, err)
		_, err = q.DeletePhoto(ctx, inGallery)
		require.NoError(t, err)
		return boom
	}), boom)

	_, err = q.CreatePhoto(ctx, photo(1))
	require.NoError(t, err)
	require.NoError(t, q.ForgetDeletedPhoto(ctx, photo(3).Sha256))

	deleted, err = q.ListDeletedPhotos(ctx)
	require.NoError(t, err)
	require.Empty(t, deleted)

	// An upload about to store its files is recorded, unless a row owns
	// them already, until its row is written.
	require.NoError(t, q.RecordStoringPhoto(ctx, photo(1).Sha256))
	require.NoError(t, q.RecordStoringPhoto(ctx, photo(4).Sha256))
	deleted, err = q.ListDeletedPhotos(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{photo(4).Sha256}, deleted)

	_, err = q.CreatePhoto(ctx, photo(4))
	require.NoError(t, err)
	deleted, err = q.ListDeletedPhotos(ctx)
	require.NoError(t, err)
	require.Empty(t, deleted)
}

func TestInTxRollsBack(t *testing.T) {
	d := openTest(t)
	boom := errors.New("boom")

	err := d.InTx(t.Context(), func(q *dbsqlc.Queries) error {
		_, err := q.CreateEvent(t.Context(), draft(2026, "julemarked"))
		require.NoError(t, err)
		return boom
	})
	require.ErrorIs(t, err, boom)

	events, err := d.Queries().ListEvents(t.Context())
	require.NoError(t, err)
	require.Empty(t, events)
}

// A connection the pool opens while a write is under way must not wait for
// it: reads in WAL mode never need the write lock.
func TestNewConnectionDoesNotWaitForAWrite(t *testing.T) {
	d := openTest(t)

	write, err := d.sql.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = write.Rollback() })

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	// Every idle connection is busy, so this read opens a new one.
	require.NoError(t, d.ReadTx(ctx, func(q *dbsqlc.Queries) error {
		_, err := q.ListEvents(ctx)
		return err
	}))
}
