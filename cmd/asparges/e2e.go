package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/kradalby/kra/tsauth"

	"github.com/kradalby/asparges/db/dbsqlc"
	"github.com/kradalby/asparges/images"
	"github.com/kradalby/asparges/server"
	"github.com/kradalby/asparges/site"
)

// e2eEpoch is where the browser tests' clock starts: their events are dated
// against it, so the suite gives the same answer on every day it runs.
var e2eEpoch = time.Date(2026, time.November, 10, 10, 0, 0, 0, site.Oslo)

// e2eClock runs from e2eEpoch at wall-clock speed, plus a shift tests move
// on.
type e2eClock struct {
	mu    sync.Mutex
	start time.Time
	shift time.Duration
}

func (c *e2eClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.start.IsZero() {
		c.start = time.Now()
	}

	return e2eEpoch.Add(time.Since(c.start) + c.shift)
}

func (c *e2eClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.shift += d
}

// e2eHooks answers the admin browser tests' hooks (e2e/admin), so they run
// against the real server: POST /__reset replaces everything with their
// seed data and answers its ids (e2eSeed), POST /__touch/{id}
// saves an event as a second editor would, POST /__crop/{id} stores crops
// unchecked. Only `serve --dev --e2e-fixtures` mounts them, and like the
// admin they answer only to a loopback Host and never to a write from
// another origin, so no page open in the developer's browser can wipe the
// data.
func e2eHooks(store *site.Store, imgs *images.Store, srv *server.Server, fixtures string) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("POST /__reset", func(w http.ResponseWriter, r *http.Request) {
		seed, shas, err := e2eReset(r.Context(), store, imgs, fixtures)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		srv.Changed(shas...)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(seed)
	})

	mux.HandleFunc("POST /__touch/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		e, err := store.Event(r.Context(), id)
		if err == nil {
			_, err = store.UpdateEvent(r.Context(), e, e.Version)
		}

		if err != nil && !errors.Is(err, site.ErrNotFound) {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		srv.Changed()
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /__crop/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		var crops map[images.Kind]images.Rect
		if err := json.NewDecoder(r.Body).Decode(&crops); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		// The store checks only the frame, so this keeps a crop under today's
		// floor, as a row stored before it.
		p, err := store.SetCrops(r.Context(), id, crops)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		srv.Changed(p.SHA256)
		w.WriteHeader(http.StatusNoContent)
	})

	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !tsauth.IsLoopbackHost(tsauth.RequestHost(r)) {
			http.Error(w, "not a loopback host", http.StatusForbidden)
			return
		}

		mux.ServeHTTP(w, r)
	}))
}

// e2eSetting marks a database --e2e-fixtures filled.
const e2eSetting = "e2e_fixtures"

var errNotE2EData = errors.New("--e2e-fixtures deletes everything, and this data directory holds data it did not make: give it an empty one")

// e2eOpen fills an empty site with the tests' data, and refuses one with
// data of any other origin: a copy of the live site has no mark.
func e2eOpen(ctx context.Context, q *dbsqlc.Queries, store *site.Store, imgs *images.Store, fixtures string) error {
	events, err := store.Events(ctx)
	if err != nil {
		return err
	}

	photos, err := store.Photos(ctx)
	if err != nil {
		return err
	}

	if len(events)+len(photos) > 0 {
		_, err := q.GetSetting(ctx, e2eSetting)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotE2EData
		}

		return err
	}

	if err := q.InsertSettingIfMissing(ctx, dbsqlc.InsertSettingIfMissingParams{Name: e2eSetting, Value: "1"}); err != nil {
		return err
	}

	_, _, err = e2eFill(ctx, store, imgs, fixtures)

	return err
}

// e2eSeed names the rows a reset makes, so the tests need not guess ids.
type e2eSeed struct {
	Landskap     int64 `json:"landskap"`
	Portrett     int64 `json:"portrett"`
	Broken       int64 `json:"broken"`
	Photographer int64 `json:"photographer"`
	Course       int64 `json:"course"`
}

// e2eBrokenSHA names an original that was never stored, so the photo store
// really fails to prepare that photo, every time it is asked to.
const e2eBrokenSHA = "0000000000000000000000000000000000000000000000000000000000000000"

// e2eReset deletes every event, photo and photographer and fills the site
// again for one admin test: with only landskap and portrett in the gallery,
// and broken, a photo nothing uses whose original is missing.
func e2eReset(ctx context.Context, store *site.Store, imgs *images.Store, fixtures string) (e2eSeed, []string, error) {
	if err := e2eWipe(ctx, store); err != nil {
		return e2eSeed{}, nil, fmt.Errorf("wipe: %w", err)
	}

	seed, photos, err := e2eFill(ctx, store, imgs, fixtures)
	if err != nil {
		return e2eSeed{}, nil, err
	}

	var (
		ids  []int64
		shas []string
	)
	for _, p := range photos {
		ids, shas = append(ids, p.ID), append(shas, p.SHA256)
	}

	if err := store.SetGallery(ctx, []int64{seed.Landskap, seed.Portrett}, ids); err != nil {
		return e2eSeed{}, nil, err
	}

	broken, _, err := store.AddPhoto(ctx, site.Photo{SHA256: e2eBrokenSHA, MIME: "image/jpeg", Width: 1200, Height: 800, Alt: "Et bilde som ikke kan leses"})
	if err != nil {
		return e2eSeed{}, nil, err
	}

	seed.Broken = broken.ID

	return seed, append(shas, broken.SHA256), nil
}

// e2eFill puts the tests' data in an empty site: a course just over at
// e2eEpoch, last year's Christmas market with further photos and a poster,
// and every photo in the gallery.
func e2eFill(ctx context.Context, store *site.Store, imgs *images.Store, fixtures string) (e2eSeed, []site.Photo, error) {
	ola, err := store.CreatePhotographer(ctx, site.Photographer{Name: "Ola Nordmann", URL: "https://example.no"})
	if err != nil {
		return e2eSeed{}, nil, err
	}

	kari, err := store.CreatePhotographer(ctx, site.Photographer{Name: "Kari Nordmann"})
	if err != nil {
		return e2eSeed{}, nil, err
	}

	photos := []site.Photo{
		{Alt: "Boder med julepynt i låven", Photographer: &ola},
		{Alt: "Kaker på et langbord", Caption: "Kaker på buffeten: rullekake, sjokoladekake og bløtkake med jordbær fra hagen, bakt til julemarkedet i låven", Photographer: &kari},
		{Alt: "Bålfat på tunet", Caption: "Tunet i desember"},
		{Alt: "Kranser på låveveggen"},
		{Alt: "Kursholder ved kjøkkenbenken"},
		{Alt: "Julemarked 15.–16. november kl. 12–16"},
	}
	ids := make([]int64, len(photos))

	for i, name := range []string{"landskap", "kaker", "tunet", "kranser", "portrett", "plakat"} {
		if photos[i], err = e2ePhoto(ctx, store, imgs, filepath.Join(fixtures, name+".jpg"), photos[i]); err != nil {
			return e2eSeed{}, nil, err
		}

		ids[i] = photos[i].ID
	}

	if err := store.SetGallery(ctx, ids, nil); err != nil {
		return e2eSeed{}, nil, err
	}

	course := site.Event{
		Title: "Takkebakstkurs", Summary: "Lær å bake lefser og flatbrød.", BodyMD: "Velkommen til kurs!",
		Start: mustDate("2026-10-31"), StartTime: "10:00", EndTime: "15:00", PriceText: "Kr 1650,-",
		MainPhoto: &photos[4],
	}
	market := site.Event{
		Title: "Julemarked", BodyMD: "Kom og handle julegaver på **Aspargesgården**.",
		Start: mustDate("2025-11-15"), End: mustDate("2025-11-16"), StartTime: "12:00", EndTime: "16:00",
		MainPhoto: &photos[0], ExtraPhotos: photos[1:4], Poster: &photos[5],
	}

	for _, e := range []*site.Event{&course, &market} {
		if *e, err = store.CreateEvent(ctx, *e); err != nil {
			return e2eSeed{}, nil, err
		}

		if _, err := store.Publish(ctx, e.ID, e.Version); err != nil {
			return e2eSeed{}, nil, err
		}
	}

	return e2eSeed{Landskap: ids[0], Portrett: ids[4], Photographer: ola.ID, Course: course.ID}, photos, nil
}

func e2eWipe(ctx context.Context, store *site.Store) error {
	events, err := store.Events(ctx)
	if err != nil {
		return err
	}

	for _, e := range events {
		if err := store.DeleteEvent(ctx, e.ID, e.Version); err != nil {
			return err
		}
	}

	// RemovePhoto takes each out of the gallery too.
	photos, err := store.Photos(ctx)
	if err != nil {
		return err
	}

	for _, p := range photos {
		if _, err := store.RemovePhoto(ctx, p.ID); err != nil {
			return err
		}
	}

	photographers, err := store.Photographers(ctx)
	if err != nil {
		return err
	}

	for _, p := range photographers {
		if err := store.DeletePhotographer(ctx, p.ID); err != nil {
			return err
		}
	}

	return nil
}

func e2ePhoto(ctx context.Context, store *site.Store, imgs *images.Store, path string, p site.Photo) (site.Photo, error) {
	f, err := os.Open(path)
	if err != nil {
		return site.Photo{}, fmt.Errorf("e2e fixture: %w", err)
	}
	defer f.Close()

	_, err = imgs.Intake(ctx, f, func(o images.Original) (err error) {
		p.SHA256, p.MIME, p.Width, p.Height = o.SHA256, o.MIME, o.Width, o.Height
		p, _, err = store.AddPhoto(ctx, p)

		return err
	})
	if err != nil {
		return site.Photo{}, fmt.Errorf("e2e fixture %s: %w", path, err)
	}

	return p, nil
}

func mustDate(s string) site.Date {
	d, err := site.ParseDate(s)
	if err != nil {
		panic(err)
	}

	return d
}
