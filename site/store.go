package site

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kradalby/asparges/db"
	"github.com/kradalby/asparges/db/dbsqlc"
	"github.com/kradalby/asparges/images"
)

// Store reads and writes the domain types through the database, applying the
// rules in this package on every write. now is the clock for timestamps and
// for anything that depends on today.
type Store struct {
	db  *db.DB
	now func() time.Time
	key images.Key // goes on every photo read
}

// NewStore returns a Store over d with the given clock, whose photos carry
// key (images.LoadKey).
func NewStore(d *db.DB, now func() time.Time, key images.Key) *Store {
	return &Store{db: d, now: now, key: key}
}

// read runs fn in one read transaction, so what it puts together from
// several tables is one moment's state, whatever is written meanwhile.
func read[T any](ctx context.Context, s *Store, fn func(*dbsqlc.Queries) (T, error)) (T, error) {
	var out T

	err := s.db.ReadTx(ctx, func(q *dbsqlc.Queries) error {
		var err error
		out, err = fn(q)

		return err
	})

	return out, err
}

// write runs fn in one transaction and returns what fn read back inside it.
// The commit is the last step that can fail: a write that reports an error
// stored nothing, and one that reports success stored all of it, so a
// caller can tie what follows a write (dropping kept pages) to its result.
func write[T any](ctx context.Context, s *Store, fn func(*dbsqlc.Queries) (T, error)) (T, error) {
	var out T

	err := s.db.InTx(ctx, func(q *dbsqlc.Queries) error {
		var err error
		out, err = fn(q)

		return err
	})
	if err != nil {
		var zero T
		return zero, err
	}

	return out, nil
}

// Events lists every event, drafts included, newest start first.
func (s *Store) Events(ctx context.Context) ([]Event, error) {
	return read(ctx, s, func(q *dbsqlc.Queries) ([]Event, error) {
		return s.events(ctx, q, "list events", q.ListEvents)
	})
}

// PublishedEvents lists the public events; Split divides them for the page.
func (s *Store) PublishedEvents(ctx context.Context) ([]Event, error) {
	return read(ctx, s, func(q *dbsqlc.Queries) ([]Event, error) {
		return s.events(ctx, q, "list published events", q.ListPublishedEvents)
	})
}

// Menu is the header links that events contribute today.
func (s *Store) Menu(ctx context.Context) ([]MenuEntry, error) {
	// Every page renders the menu, which needs no photos.
	evs, err := read(ctx, s, func(q *dbsqlc.Queries) ([]Event, error) {
		evs, _, err := datedEvents(ctx, q, "list menu events", q.ListPublishedMenuEvents)
		return evs, err
	})
	if err != nil {
		return nil, err
	}

	return Menu(evs, s.now()), nil
}

// Event loads one event by id, whatever its status.
func (s *Store) Event(ctx context.Context, id int64) (Event, error) {
	return read(ctx, s, func(q *dbsqlc.Queries) (Event, error) {
		return s.event(ctx, q, id)
	})
}

// PublishedEvent loads the public event at /arrangementer/{year}/{slug}.
func (s *Store) PublishedEvent(ctx context.Context, year int, slug string) (Event, error) {
	return read(ctx, s, func(q *dbsqlc.Queries) (Event, error) {
		return s.one(ctx, q, fmt.Sprintf("event %d/%s", year, slug), func(ctx context.Context) (dbsqlc.Event, error) {
			return q.GetPublishedEventByYearSlug(ctx, dbsqlc.GetPublishedEventByYearSlugParams{
				Year: sql.NullInt64{Int64: int64(year), Valid: true},
				Slug: slug,
			})
		})
	})
}

// NewestPublishedEvent is the latest public event with slug, the target of
// evergreen addresses such as /julemarked.
func (s *Store) NewestPublishedEvent(ctx context.Context, slug string) (Event, error) {
	return read(ctx, s, func(q *dbsqlc.Queries) (Event, error) {
		return s.one(ctx, q, "newest event "+slug, func(ctx context.Context) (dbsqlc.Event, error) {
			return q.GetNewestPublishedEventBySlug(ctx, slug)
		})
	})
}

// CreateEvent stores e as a new draft; see Revise for the rules.
func (s *Store) CreateEvent(ctx context.Context, e Event) (Event, error) {
	return write(ctx, s, func(q *dbsqlc.Queries) (Event, error) {
		return s.insert(ctx, q, e)
	})
}

func (s *Store) insert(ctx context.Context, q *dbsqlc.Queries, e Event) (Event, error) {
	e, err := s.asStored(ctx, q, e)
	if err != nil {
		return Event{}, err
	}

	next, err := Revise(nil, e)
	if err != nil {
		return Event{}, err
	}

	now := s.now()
	next.CreatedAt, next.UpdatedAt = now, now

	id, err := q.CreateEvent(ctx, createParams(next))
	if titleSlugTaken(err, next) {
		next.Slug = ""
		id, err = q.CreateEvent(ctx, createParams(next))
	}
	if err != nil {
		return Event{}, eventWriteErr(err, next)
	}

	if err := writeEventChildren(ctx, q, id, next); err != nil {
		return Event{}, err
	}

	return s.event(ctx, q, id)
}

// UpdateEvent saves an edit of an existing event; see Revise for the rules.
// seen is the Version the editor loaded: if anyone saved the event since,
// nothing is written and the error is ErrStale.
func (s *Store) UpdateEvent(ctx context.Context, e Event, seen int64) (Event, error) {
	return s.modify(ctx, e.ID, seen, func(q *dbsqlc.Queries, prev Event) (Event, error) {
		e, err := s.asStored(ctx, q, e)
		if err != nil {
			return Event{}, err
		}

		return Revise(&prev, e)
	})
}

// asStored gives each photo of e sent AsStored its words as stored, read in
// the write's transaction: the rules check what the page will show, and
// setPhotoMeta finds nothing to write or compare.
func (s *Store) asStored(ctx context.Context, q *dbsqlc.Queries, e Event) (Event, error) {
	var errs []error

	stored := func(p Photo) Photo {
		if !p.AsStored {
			return p
		}

		got, err := s.photo(ctx, q, p.ID)
		if errors.Is(err, ErrNotFound) {
			err = e.photoErr(p.ID, err)
		}
		if err != nil {
			errs = append(errs, err)
			return p
		}

		return got
	}

	if e.MainPhoto != nil {
		e.MainPhoto = new(stored(*e.MainPhoto))
	}

	e.ExtraPhotos = slices.Clone(e.ExtraPhotos)
	for i, p := range e.ExtraPhotos {
		e.ExtraPhotos[i] = stored(p)
	}

	if e.Poster != nil {
		e.Poster = new(stored(*e.Poster))
	}

	return e, errors.Join(errs...)
}

// Publish makes the event public; it fails with what is missing if it is not
// ready. seen is as for UpdateEvent.
func (s *Store) Publish(ctx context.Context, id int64, seen int64) (Event, error) {
	return s.modify(ctx, id, seen, func(_ *dbsqlc.Queries, prev Event) (Event, error) {
		return prev.Publish(s.now())
	})
}

// Unpublish hides a published event. seen is as for UpdateEvent.
func (s *Store) Unpublish(ctx context.Context, id int64, seen int64) (Event, error) {
	return s.modify(ctx, id, seen, func(_ *dbsqlc.Queries, prev Event) (Event, error) {
		return prev.Unpublish(), nil
	})
}

// CopyEvent stores a new draft made from event id; see Event.Copy. The read
// is in the write's transaction: a photo described elsewhere in between
// would make the copy's photo words stale, a conflict nobody caused.
func (s *Store) CopyEvent(ctx context.Context, id int64) (Event, error) {
	return write(ctx, s, func(q *dbsqlc.Queries) (Event, error) {
		src, err := s.event(ctx, q, id)
		if err != nil {
			return Event{}, err
		}

		return s.insert(ctx, q, src.Copy())
	})
}

// DeleteEvent removes an event with its dates and photo links. Its photos
// stay; those nothing else uses are deleted a week later (DeleteUnusedPhotos)
// unless something takes them up again. seen is as for UpdateEvent: she
// confirmed the delete of the event as she saw it, not of one someone has
// published or changed since.
func (s *Store) DeleteEvent(ctx context.Context, id, seen int64) error {
	return s.db.InTx(ctx, func(q *dbsqlc.Queries) error {
		row, err := q.GetEvent(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("event %d: %w", id, ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("loading event %d: %w", id, err)
		}

		if row.Version != seen {
			return fmt.Errorf("event %d is at version %d, editor has %d: %w", id, row.Version, seen, ErrStale)
		}

		if Status(row.Status) == Published {
			if err := listChanged(ctx, q, s.now()); err != nil {
				return err
			}
		}

		photoIDs, err := q.ListEventPhotoIDs(ctx, id)
		if err != nil {
			return fmt.Errorf("photos of event %d: %w", id, err)
		}

		n, err := q.DeleteEvent(ctx, id)
		if err != nil {
			return fmt.Errorf("deleting event %d: %w", id, err)
		}

		if n == 0 {
			return fmt.Errorf("event %d: %w", id, ErrNotFound)
		}

		return releasePhotos(ctx, q, photoIDs, s.now())
	})
}

// releasePhotos starts the unused grace period of those of ids that nothing
// uses any more, in the transaction that took them out of use: the week
// counts from then, not from the photo's last edit.
func releasePhotos(ctx context.Context, q *dbsqlc.Queries, ids []int64, now time.Time) error {
	if len(ids) == 0 {
		return nil
	}

	if err := q.ReleasePhotos(ctx, dbsqlc.ReleasePhotosParams{UpdatedAt: now.Unix(), Ids: ids}); err != nil {
		return fmt.Errorf("releasing photos %v: %w", ids, err)
	}

	return nil
}

// modify loads event id, lets change produce its next state, and stores it,
// all in one transaction so two admins cannot interleave: the event must
// still be the one the editor saw.
func (s *Store) modify(ctx context.Context, id int64, seen int64, change func(*dbsqlc.Queries, Event) (Event, error)) (Event, error) {
	return write(ctx, s, func(q *dbsqlc.Queries) (Event, error) {
		prev, err := s.event(ctx, q, id)
		if err != nil {
			return Event{}, err
		}

		if prev.Version != seen {
			return Event{}, fmt.Errorf("event %d is at version %d, editor has %d: %w", prev.ID, prev.Version, seen, ErrStale)
		}

		next, err := change(q, prev)
		if err != nil {
			return Event{}, err
		}

		next.ID, next.CreatedAt, next.UpdatedAt = prev.ID, prev.CreatedAt, s.now()
		err = q.UpdateEvent(ctx, updateParams(next))
		if titleSlugTaken(err, next) {
			next.Slug = ""
			err = q.UpdateEvent(ctx, updateParams(next))
		}
		if err != nil {
			return Event{}, eventWriteErr(err, next)
		}

		if prev.Status == Published && next.Status != Published {
			if err := listChanged(ctx, q, next.UpdatedAt); err != nil {
				return Event{}, err
			}
		}

		if err := writeEventChildren(ctx, q, id, next); err != nil {
			return Event{}, err
		}

		return s.event(ctx, q, id)
	})
}

// writeEventChildren replaces the event's extra dates and photo links.
func writeEventChildren(ctx context.Context, q *dbsqlc.Queries, id int64, e Event) error {
	before, err := q.ListEventPhotoIDs(ctx, id)
	if err != nil {
		return fmt.Errorf("photos of event %d: %w", id, err)
	}

	if err := q.DeleteEventDates(ctx, id); err != nil {
		return fmt.Errorf("clearing dates of event %d: %w", id, err)
	}

	for _, d := range e.ExtraDates {
		if err := q.InsertEventDate(ctx, dbsqlc.InsertEventDateParams{EventID: id, Date: d.String()}); err != nil {
			return fmt.Errorf("adding date %s to event %d: %w", d, id, err)
		}
	}

	if err := q.DeleteEventPhotos(ctx, id); err != nil {
		return fmt.Errorf("clearing photos of event %d: %w", id, err)
	}

	// Every stale photo is named at once, so she answers one question, not
	// one per photo; the transaction rolls back all the same.
	var stale []error

	photos := e.Photos()
	for i, p := range photos {
		role := "extra"
		switch {
		case i == 0 && e.MainPhoto != nil:
			role = "main"
		case i == len(photos)-1 && e.Poster != nil:
			role = "poster"
		}

		err := q.InsertEventPhoto(ctx, dbsqlc.InsertEventPhotoParams{
			EventID: id, PhotoID: p.ID, Role: role, Position: int64(i),
		})
		if db.IsForeignKeyViolation(err) {
			return e.photoErr(p.ID, ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("adding photo %d to event %d: %w", p.ID, id, err)
		}

		err = setPhotoMeta(ctx, q, p, e.UpdatedAt)
		switch {
		case errors.Is(err, ErrStale):
			stale = append(stale, e.photoErr(p.ID, err))
		case err != nil:
			return e.photoErr(p.ID, err)
		}
	}

	if err := errors.Join(stale...); err != nil {
		return err
	}

	return releasePhotos(ctx, q, before, e.UpdatedAt)
}

// setPhotoMeta stores p's alt text, caption and credit, the fields an event
// form and the gallery edit. An unchanged photo is left alone, so its pages'
// lastmod stays put. p.Version is the version the editor loaded: events and
// the gallery share photos, and if it was changed since, writing hers would
// undo that change unseen, so the write fails with ErrStale. An edit never
// breaks a live page, whichever screen it comes from: a photo a published
// event shows keeps its alt text (ErrAltRequired).
func setPhotoMeta(ctx context.Context, q *dbsqlc.Queries, p Photo, now time.Time) error {
	row, err := q.GetPhoto(ctx, p.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("photo %d: %w", p.ID, ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("loading photo %d: %w", p.ID, err)
	}

	ref := photographerRef(p.Photographer)
	if row.Alt == p.Alt && row.Caption == p.Caption && row.PhotographerID == ref {
		return nil
	}

	if row.Version != p.Version {
		return fmt.Errorf("photo %d is at version %d, editor has %d: %w", p.ID, row.Version, p.Version, ErrStale)
	}

	if strings.TrimSpace(p.Alt) == "" {
		events, err := q.ListPhotoEvents(ctx, p.ID)
		if err != nil {
			return fmt.Errorf("events of photo %d: %w", p.ID, err)
		}

		for _, e := range events {
			if Status(e.Status) == Published {
				return fmt.Errorf("%w: published event %d shows photo %d", ErrAltRequired, e.ID, p.ID)
			}
		}
	}

	_, err = q.UpdatePhotoMeta(ctx, dbsqlc.UpdatePhotoMetaParams{
		Alt: p.Alt, Caption: p.Caption, PhotographerID: ref, UpdatedAt: now.Unix(), ID: p.ID,
	})
	if db.IsForeignKeyViolation(err) {
		return fmt.Errorf("photographer %d: %w", ref.Int64, ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("updating photo %d: %w", p.ID, err)
	}

	return nil
}

// titleSlugTaken reports whether err is another event holding the address
// a draft's title made. She gave none, so the draft saves without one, as
// with a title that makes none (Apply), and publishing asks for one.
func titleSlugTaken(err error, e Event) bool {
	return db.IsUniqueViolation(err) && e.SlugFromTitle && !e.SlugFrozen()
}

func eventWriteErr(err error, e Event) error {
	if db.IsUniqueViolation(err) {
		return fieldErr(FieldSlug, fmt.Errorf("%w: %d/%s", ErrSlugTaken, e.Year, e.Slug))
	}

	return fmt.Errorf("writing event %q: %w", e.Title, err)
}

func (s *Store) event(ctx context.Context, q *dbsqlc.Queries, id int64) (Event, error) {
	return s.one(ctx, q, fmt.Sprintf("event %d", id), func(ctx context.Context) (dbsqlc.Event, error) {
		return q.GetEvent(ctx, id)
	})
}

func (s *Store) one(ctx context.Context, q *dbsqlc.Queries, what string, get func(context.Context) (dbsqlc.Event, error)) (Event, error) {
	evs, err := s.events(ctx, q, what, func(ctx context.Context) ([]dbsqlc.Event, error) {
		row, err := get(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%s: %w", what, ErrNotFound)
		}

		return []dbsqlc.Event{row}, err
	})
	if err != nil {
		return Event{}, err
	}

	return evs[0], nil
}

// events loads rows with their dates and photos. q must be a transaction,
// or a photo saved between its queries could be linked but not loaded.
func (s *Store) events(ctx context.Context, q *dbsqlc.Queries, what string, list func(context.Context) ([]dbsqlc.Event, error)) ([]Event, error) {
	out, ids, err := datedEvents(ctx, q, what, list)
	if err != nil {
		return nil, err
	}

	linkRows, err := q.ListEventPhotos(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("listing event photos: %w", err)
	}

	photoIDs := make([]int64, 0, len(linkRows))
	for _, l := range linkRows {
		photoIDs = append(photoIDs, l.PhotoID)
	}

	photos, err := s.photosByID(ctx, q, photoIDs)
	if err != nil {
		return nil, err
	}

	byEvent := make(map[int64]*Event, len(out))
	for i := range out {
		byEvent[out[i].ID] = &out[i]
	}

	for _, l := range linkRows {
		e := byEvent[l.EventID]

		p, ok := photos[l.PhotoID]
		if !ok {
			return nil, fmt.Errorf("event %d links photo %d, which is not there", l.EventID, l.PhotoID)
		}

		switch l.Role {
		case "main":
			e.MainPhoto = &p
		case "poster":
			e.Poster = &p
		default:
			e.ExtraPhotos = append(e.ExtraPhotos, p)
		}
	}

	return out, nil
}

// datedEvents loads rows with their dates only, and their ids.
func datedEvents(ctx context.Context, q *dbsqlc.Queries, what string, list func(context.Context) ([]dbsqlc.Event, error)) ([]Event, []int64, error) {
	rows, err := list(ctx)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, nil, err
		}

		return nil, nil, fmt.Errorf("%s: %w", what, err)
	}

	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}

	dateRows, err := q.ListEventDates(ctx, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("listing event dates: %w", err)
	}

	dates := map[int64][]Date{}
	for _, r := range dateRows {
		d, err := ParseDate(r.Date)
		if err != nil {
			return nil, nil, fmt.Errorf("event %d: %w", r.EventID, err)
		}
		dates[r.EventID] = append(dates[r.EventID], d)
	}

	out := make([]Event, 0, len(rows))
	for _, r := range rows {
		e, err := eventFromRow(r)
		if err != nil {
			return nil, nil, err
		}

		e.ExtraDates = dates[r.ID]
		out = append(out, e)
	}

	return out, ids, nil
}

func eventFromRow(r dbsqlc.Event) (Event, error) {
	e := Event{
		ID:            r.ID,
		Year:          int(r.Year.Int64),
		Slug:          r.Slug,
		SlugFromTitle: r.SlugFromTitle != 0,
		Title:         r.Title,
		Summary:       strings.TrimSpace(r.Summary), // a blank one is none, whatever stored it
		BodyMD:        r.BodyMd,
		StartTime:     r.StartTime,
		EndTime:       r.EndTime,
		PriceText:     r.PriceText,
		TicketURL:     r.TicketUrl,
		ShowInMenu:    r.ShowInMenu != 0,
		MenuLabel:     r.MenuLabel,
		Status:        Status(r.Status),
		Cancelled:     r.Cancelled != 0,
		PublishedAt:   fromUnixNull(r.PublishedAt),
		CreatedAt:     fromUnix(r.CreatedAt),
		UpdatedAt:     fromUnix(r.UpdatedAt),
		Version:       r.Version,
	}

	var err error
	if e.Start, err = parseOptionalDate(r.StartDate); err != nil {
		return Event{}, fmt.Errorf("event %d: %w", r.ID, err)
	}

	if e.End, err = parseOptionalDate(r.EndDate); err != nil {
		return Event{}, fmt.Errorf("event %d: %w", r.ID, err)
	}

	return e, nil
}

func createParams(e Event) dbsqlc.CreateEventParams {
	return dbsqlc.CreateEventParams{
		Year:          sql.NullInt64{Int64: int64(e.Year), Valid: e.Year != 0},
		Slug:          e.Slug,
		Title:         e.Title,
		Summary:       e.Summary,
		BodyMd:        e.BodyMD,
		StartDate:     e.Start.String(),
		StartTime:     e.StartTime,
		EndDate:       e.End.String(),
		EndTime:       e.EndTime,
		PriceText:     e.PriceText,
		TicketUrl:     e.TicketURL,
		ShowInMenu:    boolInt(e.ShowInMenu),
		MenuLabel:     e.MenuLabel,
		Status:        string(e.Status),
		Cancelled:     boolInt(e.Cancelled),
		PublishedAt:   toUnixNull(e.PublishedAt),
		CreatedAt:     e.CreatedAt.Unix(),
		UpdatedAt:     e.UpdatedAt.Unix(),
		SlugFromTitle: boolInt(e.SlugFromTitle),
	}
}

func updateParams(e Event) dbsqlc.UpdateEventParams {
	c := createParams(e)

	return dbsqlc.UpdateEventParams{
		Year: c.Year, Slug: c.Slug, Title: c.Title, Summary: c.Summary, BodyMd: c.BodyMd,
		StartDate: c.StartDate, StartTime: c.StartTime, EndDate: c.EndDate, EndTime: c.EndTime,
		PriceText: c.PriceText, TicketUrl: c.TicketUrl, ShowInMenu: c.ShowInMenu, MenuLabel: c.MenuLabel,
		Status: c.Status, Cancelled: c.Cancelled, PublishedAt: c.PublishedAt, UpdatedAt: c.UpdatedAt,
		SlugFromTitle: c.SlugFromTitle, ID: e.ID,
	}
}

// AddPhoto records an uploaded original with the centred crop of every kind
// it is large enough for (for the rest, see images.groups), and reports
// whether it is new. The same content twice is one photo: the stored one is
// returned as it is. If nothing uses it, its unused grace period
// (DeleteUnusedPhotos) restarts, since uploading it again means someone is
// about to use it; one in use is left alone, as its pages are.
func (s *Store) AddPhoto(ctx context.Context, p Photo) (Photo, bool, error) {
	now := s.now().Unix()
	created := false

	stored, err := write(ctx, s, func(q *dbsqlc.Queries) (Photo, error) {
		id, err := q.GetPhotoIDBySha256(ctx, p.SHA256)
		switch {
		case err == nil:
			if err := releasePhotos(ctx, q, []int64{id}, s.now()); err != nil {
				return Photo{}, err
			}

			return s.photo(ctx, q, id)
		case !errors.Is(err, sql.ErrNoRows):
			return Photo{}, fmt.Errorf("finding photo %s: %w", p.SHA256, err)
		}

		id, err = q.CreatePhoto(ctx, dbsqlc.CreatePhotoParams{
			Sha256:         p.SHA256,
			Mime:           p.MIME,
			Width:          int64(p.Width),
			Height:         int64(p.Height),
			Alt:            p.Alt,
			Caption:        p.Caption,
			PhotographerID: photographerRef(p.Photographer),
			CreatedAt:      now,
			UpdatedAt:      now,
		})
		if db.IsForeignKeyViolation(err) {
			return Photo{}, fmt.Errorf("photographer %d: %w", p.Photographer.ID, ErrNotFound)
		}
		if err != nil {
			return Photo{}, fmt.Errorf("adding photo %s: %w", p.SHA256, err)
		}

		for _, k := range images.CropKinds {
			r, err := images.DefaultCrop(k, p.Width, p.Height)
			if err != nil {
				continue
			}

			if err := upsertCrop(ctx, q, id, k, r); err != nil {
				return Photo{}, err
			}
		}

		created = true

		return s.photo(ctx, q, id)
	})

	return stored, created, err
}

// Photo loads one photo with its crops.
func (s *Store) Photo(ctx context.Context, id int64) (Photo, error) {
	return read(ctx, s, func(q *dbsqlc.Queries) (Photo, error) {
		return s.photo(ctx, q, id)
	})
}

func (s *Store) photo(ctx context.Context, q *dbsqlc.Queries, id int64) (Photo, error) {
	row, err := q.GetPhoto(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Photo{}, fmt.Errorf("photo %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return Photo{}, fmt.Errorf("loading photo %d: %w", id, err)
	}

	crops, err := q.ListPhotoCrops(ctx, id)
	if err != nil {
		return Photo{}, fmt.Errorf("loading crops of photo %d: %w", id, err)
	}

	p := s.photoFromRow(row)
	for _, c := range crops {
		p.Crops[images.Kind(c.Kind)] = rectFromRow(c)
	}

	if row.PhotographerID.Valid {
		ph, err := q.GetPhotographer(ctx, row.PhotographerID.Int64)
		if err != nil {
			return Photo{}, fmt.Errorf("loading photographer of photo %d: %w", id, err)
		}
		p.Photographer = new(photographerFromRow(ph))
	}

	return p, nil
}

// Photos lists every photo with its crops, oldest first. images/ derives its
// expected file set from this.
func (s *Store) Photos(ctx context.Context) ([]Photo, error) {
	return read(ctx, s, func(q *dbsqlc.Queries) ([]Photo, error) {
		list, _, err := s.allPhotos(ctx, q)
		return list, err
	})
}

// UpdatePhoto saves the editable fields of p: alt text, caption and
// photographer, which a nil Photographer clears; see setPhotoMeta for the
// rules, p.Version included.
func (s *Store) UpdatePhoto(ctx context.Context, p Photo) (Photo, error) {
	return write(ctx, s, func(q *dbsqlc.Queries) (Photo, error) {
		if err := setPhotoMeta(ctx, q, p, s.now()); err != nil {
			field := Field("")
			if errors.Is(err, ErrAltRequired) {
				field = FieldAlt
			}

			return Photo{}, &FieldError{Field: field, PhotoID: p.ID, Err: err}
		}

		return s.photo(ctx, q, p.ID)
	})
}

// Gallery lists the gallery's photos in order.
func (s *Store) Gallery(ctx context.Context) ([]Photo, error) {
	return read(ctx, s, func(q *dbsqlc.Queries) ([]Photo, error) {
		ids, err := q.ListGalleryPhotoIDs(ctx)
		if err != nil {
			return nil, fmt.Errorf("listing gallery: %w", err)
		}

		byID, err := s.photosByID(ctx, q, ids)
		if err != nil {
			return nil, err
		}

		out := make([]Photo, 0, len(ids))
		for _, id := range ids {
			p, ok := byID[id]
			if !ok {
				return nil, fmt.Errorf("gallery lists photo %d, which is not there", id)
			}

			out = append(out, p)
		}

		return out, nil
	})
}

// SetGallery replaces the gallery with photoIDs, in that order. seen is the
// gallery the order was made from: if it is not the stored one, someone
// else changed it since, and nothing is written (ErrStale), so their added
// photo is never dropped unseen. A photo it leaves out that nothing else
// uses is deleted a week later (DeleteUnusedPhotos) unless something takes
// it up again.
func (s *Store) SetGallery(ctx context.Context, photoIDs, seen []int64) error {
	now := s.now()

	return s.db.InTx(ctx, func(q *dbsqlc.Queries) error {
		before, err := q.ListGalleryPhotoIDs(ctx)
		if err != nil {
			return fmt.Errorf("listing gallery: %w", err)
		}

		if !slices.Equal(before, seen) {
			return fmt.Errorf("gallery is %v, editor has %v: %w", before, seen, ErrStale)
		}

		if err := q.DeleteGallery(ctx); err != nil {
			return fmt.Errorf("clearing gallery: %w", err)
		}

		for i, id := range photoIDs {
			err := q.InsertGalleryPhoto(ctx, dbsqlc.InsertGalleryPhotoParams{PhotoID: id, Position: int64(i), UpdatedAt: now.Unix()})
			switch {
			case db.IsForeignKeyViolation(err):
				return fmt.Errorf("photo %d: %w", id, ErrNotFound)
			case db.IsUniqueViolation(err):
				return fmt.Errorf("photo %d is in the gallery twice: %w", id, ErrDuplicatePhoto)
			case err != nil:
				return fmt.Errorf("adding photo %d to gallery: %w", id, err)
			}
		}

		if err := recordChange(ctx, q, galleryChangedSetting, now); err != nil {
			return err
		}

		return releasePhotos(ctx, q, before, now)
	})
}

// GalleryUpdatedAt is the last change to the gallery page, for the sitemap:
// to its photos, or the last taken out of it; zero for one never filled.
func (s *Store) GalleryUpdatedAt(ctx context.Context) (time.Time, error) {
	ts, err := s.db.Queries().GalleryUpdatedAt(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("gallery lastmod: %w", err)
	}

	at, err := s.changedAt(ctx, galleryChangedSetting)
	if err != nil {
		return time.Time{}, err
	}

	if t := fromUnix(ts); ts != 0 && t.After(at) {
		at = t
	}

	return at, nil
}

// Photographers lists every photographer for the admin's picker,
// alphabetically whatever the case.
func (s *Store) Photographers(ctx context.Context) ([]Photographer, error) {
	rows, err := s.db.Queries().ListPhotographers(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing photographers: %w", err)
	}

	out := make([]Photographer, 0, len(rows))
	for _, r := range rows {
		out = append(out, photographerFromRow(r))
	}

	return out, nil
}

// Photographer loads one photographer.
func (s *Store) Photographer(ctx context.Context, id int64) (Photographer, error) {
	return photographer(ctx, s.db.Queries(), id)
}

func photographer(ctx context.Context, q *dbsqlc.Queries, id int64) (Photographer, error) {
	r, err := q.GetPhotographer(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Photographer{}, fmt.Errorf("photographer %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return Photographer{}, fmt.Errorf("loading photographer %d: %w", id, err)
	}

	return photographerFromRow(r), nil
}

// PhotographerByName finds the photographer who has name, as names are
// compared: see nameKey.
func (s *Store) PhotographerByName(ctx context.Context, name string) (Photographer, error) {
	r, err := s.db.Queries().GetPhotographerByNameKey(ctx, nameKey(name))
	if errors.Is(err, sql.ErrNoRows) {
		return Photographer{}, fmt.Errorf("photographer %q: %w", name, ErrNotFound)
	}
	if err != nil {
		return Photographer{}, fmt.Errorf("finding photographer %q: %w", name, err)
	}

	return photographerFromRow(r), nil
}

// CreatePhotographer stores a new photographer; see Photographer.Normalize.
// A name already used, whatever its case or spacing, is ErrPhotographerTaken.
func (s *Store) CreatePhotographer(ctx context.Context, p Photographer) (Photographer, error) {
	p, err := p.Normalize()
	if err != nil {
		return Photographer{}, err
	}

	return write(ctx, s, func(q *dbsqlc.Queries) (Photographer, error) {
		id, err := q.CreatePhotographer(ctx, dbsqlc.CreatePhotographerParams{
			Name: p.Name, NameKey: nameKey(p.Name), Url: p.URL,
		})
		if db.IsUniqueViolation(err) {
			return Photographer{}, fmt.Errorf("%w: %q", ErrPhotographerTaken, p.Name)
		}
		if err != nil {
			return Photographer{}, fmt.Errorf("creating photographer %q: %w", p.Name, err)
		}

		return photographer(ctx, q, id)
	})
}

// UpdatePhotographer saves p's name and link. The photos crediting p count as
// changed, since every page showing them does.
func (s *Store) UpdatePhotographer(ctx context.Context, p Photographer) (Photographer, error) {
	p, err := p.Normalize()
	if err != nil {
		return Photographer{}, err
	}

	return write(ctx, s, func(q *dbsqlc.Queries) (Photographer, error) {
		n, err := q.UpdatePhotographer(ctx, dbsqlc.UpdatePhotographerParams{
			Name: p.Name, NameKey: nameKey(p.Name), Url: p.URL, ID: p.ID,
		})
		switch {
		case db.IsUniqueViolation(err):
			return Photographer{}, fmt.Errorf("%w: %q", ErrPhotographerTaken, p.Name)
		case err != nil:
			return Photographer{}, fmt.Errorf("updating photographer %d: %w", p.ID, err)
		case n == 0:
			return Photographer{}, fmt.Errorf("photographer %d: %w", p.ID, ErrNotFound)
		}

		err = q.TouchPhotographerPhotos(ctx, dbsqlc.TouchPhotographerPhotosParams{
			UpdatedAt: s.now().Unix(), PhotographerID: photographerRef(&p),
		})
		if err != nil {
			return Photographer{}, fmt.Errorf("touching photos of photographer %d: %w", p.ID, err)
		}

		return photographer(ctx, q, p.ID)
	})
}

// DeletePhotographer removes a photographer no photo credits.
func (s *Store) DeletePhotographer(ctx context.Context, id int64) error {
	n, err := s.db.Queries().DeletePhotographer(ctx, id)
	if db.IsForeignKeyViolation(err) {
		return fmt.Errorf("photographer %d: %w", id, ErrPhotographerInUse)
	}
	if err != nil {
		return fmt.Errorf("deleting photographer %d: %w", id, err)
	}

	if n == 0 {
		return fmt.Errorf("photographer %d: %w", id, ErrNotFound)
	}

	return nil
}

// allPhotos loads every photo with its crops and photographer, by id order
// and by id. q must be a transaction; see mergePhotos.
func (s *Store) allPhotos(ctx context.Context, q *dbsqlc.Queries) ([]Photo, map[int64]Photo, error) {
	rows, err := q.ListPhotos(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("listing photos: %w", err)
	}

	photographers, err := q.ListPhotographers(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("listing photographers: %w", err)
	}

	crops, err := q.ListAllPhotoCrops(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("listing crops: %w", err)
	}

	return s.mergePhotos(rows, photographers, crops)
}

// photosByID loads the photos ids names with their crops and photographer,
// as allPhotos does for every photo.
//
// shortcut: one bound parameter per id, and SQLite caps them per statement;
// chunk ids if a page ever shows that many photos.
func (s *Store) photosByID(ctx context.Context, q *dbsqlc.Queries, ids []int64) (map[int64]Photo, error) {
	rows, err := q.ListPhotosByID(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("listing photos: %w", err)
	}

	photographers, err := q.ListPhotographers(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing photographers: %w", err)
	}

	crops, err := q.ListPhotoCropsByPhotoID(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("listing crops: %w", err)
	}

	_, byID, err := s.mergePhotos(rows, photographers, crops)

	return byID, err
}

// mergePhotos puts photos together from their tables' rows. Rows read
// outside one transaction can disagree (a crop of a photo saved after the
// photos were listed); that is an error here, never a crash.
func (s *Store) mergePhotos(rows []dbsqlc.Photo, photographerRows []dbsqlc.Photographer, crops []dbsqlc.PhotoCrop) ([]Photo, map[int64]Photo, error) {
	photographers := make(map[int64]Photographer, len(photographerRows))
	for _, r := range photographerRows {
		photographers[r.ID] = photographerFromRow(r)
	}

	list := make([]Photo, 0, len(rows))
	byID := make(map[int64]Photo, len(rows))
	for _, r := range rows {
		p := s.photoFromRow(r)
		if r.PhotographerID.Valid {
			ph, ok := photographers[r.PhotographerID.Int64]
			if !ok {
				return nil, nil, fmt.Errorf("photo %d credits photographer %d, who is not there", r.ID, r.PhotographerID.Int64)
			}
			p.Photographer = &ph
		}
		list = append(list, p)
		byID[p.ID] = p
	}

	// Crops is a map, so the list and byID share each photo's crops.
	for _, c := range crops {
		p, ok := byID[c.PhotoID]
		if !ok {
			return nil, nil, fmt.Errorf("crop %s of photo %d, which is not there", c.Kind, c.PhotoID)
		}
		p.Crops[images.Kind(c.Kind)] = rectFromRow(c)
	}

	return list, byID, nil
}

func (s *Store) photoFromRow(r dbsqlc.Photo) Photo {
	return Photo{
		ID:        r.ID,
		SHA256:    r.Sha256,
		MIME:      r.Mime,
		Width:     int(r.Width),
		Height:    int(r.Height),
		Alt:       r.Alt,
		Caption:   r.Caption,
		Crops:     map[images.Kind]images.Rect{},
		CreatedAt: fromUnix(r.CreatedAt),
		UpdatedAt: fromUnix(r.UpdatedAt),
		Version:   r.Version,
		Key:       s.key,
	}
}

func photographerFromRow(r dbsqlc.Photographer) Photographer {
	return Photographer{ID: r.ID, Name: r.Name, URL: r.Url}
}

func photographerRef(p *Photographer) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}

	return sql.NullInt64{Int64: p.ID, Valid: true}
}

func rectFromRow(c dbsqlc.PhotoCrop) images.Rect {
	return images.Rect{X: int(c.X), Y: int(c.Y), W: int(c.W), H: int(c.H)}
}

func parseOptionalDate(s string) (Date, error) {
	if s == "" {
		return Date{}, nil
	}

	return ParseDate(s)
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}

	return 0
}

func fromUnix(ts int64) time.Time { return time.Unix(ts, 0).UTC() }

func fromUnixNull(ts sql.NullInt64) time.Time {
	if !ts.Valid {
		return time.Time{}
	}

	return fromUnix(ts.Int64)
}

func toUnixNull(t time.Time) sql.NullInt64 {
	return sql.NullInt64{Int64: t.Unix(), Valid: !t.IsZero()}
}
