package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/chasefleming/elem-go"

	"github.com/kradalby/asparges/pages"
	"github.com/kradalby/asparges/site"
)

// adminAPI registers every route of docs/admin-api.md.
func (s *Server) adminAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/api/me", s.me)

	mux.HandleFunc("GET /admin/api/events", s.listEvents)
	mux.HandleFunc("POST /admin/api/events", s.createEvent)
	mux.HandleFunc("GET /admin/api/events/{id}", s.withEvent(func(w http.ResponseWriter, r *http.Request, e site.Event) {
		s.writeJSON(w, r, http.StatusOK, s.eventJSON(e))
	}))
	mux.HandleFunc("PUT /admin/api/events/{id}", s.withEvent(s.updateEvent))
	mux.HandleFunc("POST /admin/api/events/{id}/publish", s.withEvent(s.publishEvent))
	mux.HandleFunc("POST /admin/api/events/{id}/unpublish", s.withEvent(s.unpublishEvent))
	mux.HandleFunc("POST /admin/api/events/{id}/copy", s.withEvent(s.copyEvent))
	mux.HandleFunc("DELETE /admin/api/events/{id}", s.withEvent(s.deleteEvent))
	mux.HandleFunc("POST /admin/api/preview", s.preview)

	s.photoRoutes(mux)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, r, http.StatusOK, map[string]string{"name": userOf(r.Context()).Name, "siteUrl": s.cfg.BaseURL})
}

type eventJSON struct {
	ID         int64  `json:"id"`
	Status     string `json:"status"`
	Slug       string `json:"slug"`
	SlugFrozen bool   `json:"slugFrozen"`
	// SlugFromTitle says the slug follows the title until first publish.
	SlugFromTitle bool        `json:"slugFromTitle"`
	Year          int         `json:"year"`
	Path          string      `json:"path"`
	URL           string      `json:"url"`
	DateText      string      `json:"dateText"`
	IsOver        bool        `json:"isOver"`
	Title         string      `json:"title"`
	Summary       string      `json:"summary"`
	Body          string      `json:"body"`
	Start         string      `json:"start"`
	StartTime     string      `json:"startTime"`
	End           string      `json:"end"`
	EndTime       string      `json:"endTime"`
	ExtraDates    []string    `json:"extraDates"`
	PriceText     string      `json:"priceText"`
	TicketURL     string      `json:"ticketUrl"`
	ShowInMenu    bool        `json:"showInMenu"`
	MenuLabel     string      `json:"menuLabel"`
	Cancelled     bool        `json:"cancelled"`
	MainPhoto     *photoJSON  `json:"mainPhoto"`
	ExtraPhotos   []photoJSON `json:"extraPhotos"`
	Poster        *photoJSON  `json:"poster"`
	PublishedAt   *string     `json:"publishedAt"`
	CreatedAt     string      `json:"createdAt"`
	UpdatedAt     string      `json:"updatedAt"`
	Version       int64       `json:"version"`
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func (s *Server) eventJSON(e site.Event) eventJSON {
	return s.eventJSONWith(e, s.photoJSON)
}

// eventJSONWith is eventJSON with photo making each photo's JSON.
func (s *Server) eventJSONWith(e site.Event, photo func(site.Photo) photoJSON) eventJSON {
	out := eventJSON{
		ID: e.ID, Status: string(e.Status), Slug: e.Slug, SlugFrozen: e.SlugFrozen(), SlugFromTitle: e.SlugFromTitle, Year: e.Year,
		DateText: e.DateLine(), IsOver: e.IsOver(s.cfg.Now()),
		Title: e.Title, Summary: e.Summary, Body: e.BodyMD,
		Start: e.Start.String(), StartTime: e.StartTime, End: e.End.String(), EndTime: e.EndTime,
		ExtraDates: []string{}, PriceText: e.PriceText, TicketURL: e.TicketURL,
		ShowInMenu: e.ShowInMenu, MenuLabel: e.MenuLabel, Cancelled: e.Cancelled,
		ExtraPhotos: []photoJSON{},
		CreatedAt:   stamp(e.CreatedAt), UpdatedAt: stamp(e.UpdatedAt), Version: e.Version,
	}

	// An address needs both its parts: no date or no title yet, no page.
	if e.Year != 0 && e.Slug != "" {
		out.Path = e.Path()
		out.URL = s.cfg.BaseURL + out.Path
	}

	for _, d := range e.ExtraDates {
		out.ExtraDates = append(out.ExtraDates, d.String())
	}

	if e.MainPhoto != nil {
		out.MainPhoto = new(photo(*e.MainPhoto))
	}

	for _, p := range e.ExtraPhotos {
		out.ExtraPhotos = append(out.ExtraPhotos, photo(p))
	}

	if e.Poster != nil {
		out.Poster = new(photo(*e.Poster))
	}

	if !e.PublishedAt.IsZero() {
		out.PublishedAt = new(stamp(e.PublishedAt))
	}

	return out
}

type photoRefJSON struct {
	ID int64 `json:"id"`
	// Alt left out (nil) takes the photo as stored: words she did not edit
	// are neither written nor compared, so they never conflict.
	Alt *string `json:"alt"`
	// Caption left out (nil) keeps the stored one.
	Caption        *string `json:"caption"`
	PhotographerID *int64  `json:"photographerId"`
	// Version is the photo's version the form loaded.
	Version int64 `json:"version"`
}

// eventInput is the form: an event's editable fields, photos by reference.
type eventInput struct {
	Version     int64          `json:"version"`
	Slug        string         `json:"slug"`
	Title       string         `json:"title"`
	Summary     string         `json:"summary"`
	Body        string         `json:"body"`
	Start       string         `json:"start"`
	StartTime   string         `json:"startTime"`
	End         string         `json:"end"`
	EndTime     string         `json:"endTime"`
	ExtraDates  []string       `json:"extraDates"`
	PriceText   string         `json:"priceText"`
	TicketURL   string         `json:"ticketUrl"`
	ShowInMenu  bool           `json:"showInMenu"`
	MenuLabel   string         `json:"menuLabel"`
	Cancelled   bool           `json:"cancelled"`
	MainPhoto   *photoRefJSON  `json:"mainPhoto"`
	ExtraPhotos []photoRefJSON `json:"extraPhotos"`
	Poster      *photoRefJSON  `json:"poster"`
}

// toEvent turns the form into an event, loading each photo it refers to
// and setting the alt text, caption and credit a reference carries. strict is for
// saves: an unreadable date is an error; a preview leaves it out.
func (s *Server) toEvent(ctx context.Context, in eventInput, strict bool) (site.Event, error) {
	e := site.Event{
		Slug:       strings.TrimSpace(in.Slug),
		Title:      strings.TrimSpace(in.Title),
		Summary:    strings.TrimSpace(in.Summary),
		BodyMD:     in.Body,
		StartTime:  in.StartTime,
		EndTime:    in.EndTime,
		PriceText:  strings.TrimSpace(in.PriceText),
		TicketURL:  strings.TrimSpace(in.TicketURL),
		ShowInMenu: in.ShowInMenu,
		MenuLabel:  strings.TrimSpace(in.MenuLabel),
		Cancelled:  in.Cancelled,
	}

	var errs []error

	date := func(f site.Field, s string) site.Date {
		if s == "" {
			return site.Date{}
		}

		d, err := site.ParseDate(s)
		if err != nil && strict {
			errs = append(errs, &site.FieldError{Field: f, Err: err})
		}

		return d
	}

	e.Start = date(site.FieldStart, in.Start)
	e.End = date(site.FieldEnd, in.End)

	for _, x := range in.ExtraDates {
		if d := date(site.FieldExtraDates, x); !d.IsZero() {
			e.ExtraDates = append(e.ExtraDates, d)
		}
	}

	photo := func(f site.Field, ref photoRefJSON) (site.Photo, bool) {
		p, err := s.cfg.Store.Photo(ctx, ref.ID)
		if err != nil {
			errs = append(errs, &site.FieldError{Field: f, PhotoID: ref.ID, Err: err})
			return site.Photo{}, false
		}

		if ref.Alt == nil {
			p.AsStored = true
			return p, true
		}

		p.Alt, p.Photographer, p.Version = *ref.Alt, nil, ref.Version
		if ref.Caption != nil {
			p.Caption = *ref.Caption
		}

		if ref.PhotographerID != nil {
			ph, err := s.cfg.Store.Photographer(ctx, *ref.PhotographerID)
			if err != nil {
				errs = append(errs, &site.FieldError{Field: f, PhotoID: ref.ID, Err: err})
				return site.Photo{}, false
			}

			p.Photographer = &ph
		}

		return p, true
	}

	if in.MainPhoto != nil {
		if p, ok := photo(site.FieldMainPhoto, *in.MainPhoto); ok {
			e.MainPhoto = &p
		}
	}

	for _, ref := range in.ExtraPhotos {
		if p, ok := photo(site.FieldExtraPhotos, ref); ok {
			e.ExtraPhotos = append(e.ExtraPhotos, p)
		}
	}

	if in.Poster != nil {
		if p, ok := photo(site.FieldPoster, *in.Poster); ok {
			e.Poster = &p
		}
	}

	return e, errors.Join(errs...)
}

func (s *Server) withEvent(h func(http.ResponseWriter, *http.Request, site.Event)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := pathID(r)
		if err == nil {
			var e site.Event
			if e, err = s.cfg.Store.Event(r.Context(), id); err == nil {
				h(w, r, e)
				return
			}
		}

		s.apiFail(w, r, err, nil)
	}
}

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
	all, err := s.cfg.Store.Events(r.Context())
	if err != nil {
		s.apiFail(w, r, err, nil)
		return
	}

	var drafts, published []site.Event

	for _, e := range all {
		if e.Status == site.Published {
			published = append(published, e)
		} else {
			drafts = append(drafts, e)
		}
	}

	slices.SortStableFunc(drafts, func(a, b site.Event) int {
		return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), cmp.Compare(b.ID, a.ID))
	})

	upcoming, past := site.Split(published, s.cfg.Now())

	// A photo's status reads its files, and a copied event's photos are its
	// original's: each photo is made once, however many events show it.
	photos := map[int64]photoJSON{}
	photo := func(p site.Photo) photoJSON {
		j, ok := photos[p.ID]
		if !ok {
			j = s.photoJSON(p)
			photos[p.ID] = j
		}

		return j
	}

	eventsJSON := func(events []site.Event) []eventJSON {
		out := make([]eventJSON, len(events))
		for i, e := range events {
			out[i] = s.eventJSONWith(e, photo)
		}

		return out
	}

	s.writeJSON(w, r, http.StatusOK, map[string][]eventJSON{
		"upcoming": eventsJSON(upcoming), "drafts": eventsJSON(drafts), "past": eventsJSON(past),
	})
}

func (s *Server) createEvent(w http.ResponseWriter, r *http.Request) {
	var in eventInput
	if err := readJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err, nil)
		return
	}

	e, err := s.toEvent(r.Context(), in, true)
	if err == nil {
		e, err = s.cfg.Store.CreateEvent(r.Context(), e)
	}

	if err != nil {
		s.writeFailed(w, r, err, 0)
		return
	}

	s.Changed()
	s.audit(r, "event created", "event", e.ID, "title", e.Title)
	s.writeJSON(w, r, http.StatusCreated, s.eventJSON(e))
}

func (s *Server) updateEvent(w http.ResponseWriter, r *http.Request, prev site.Event) {
	var in eventInput
	if err := readJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err, nil)
		return
	}

	e, err := s.toEvent(r.Context(), in, true)
	if err == nil {
		e.ID = prev.ID
		e, err = s.cfg.Store.UpdateEvent(r.Context(), e, in.Version)
	}

	s.eventWritten(w, r, e, err, "event saved")
}

func (s *Server) publishEvent(w http.ResponseWriter, r *http.Request, prev site.Event) {
	seen, ok := s.readSeen(w, r)
	if !ok {
		return
	}

	e, err := s.cfg.Store.Publish(r.Context(), prev.ID, seen)
	s.eventWritten(w, r, e, err, "event published")
}

func (s *Server) unpublishEvent(w http.ResponseWriter, r *http.Request, prev site.Event) {
	seen, ok := s.readSeen(w, r)
	if !ok {
		return
	}

	e, err := s.cfg.Store.Unpublish(r.Context(), prev.ID, seen)
	s.eventWritten(w, r, e, err, "event unpublished")
}

// readSeen reads the version of the event the app last loaded; a missing
// one is 0, which no stored event has.
func (s *Server) readSeen(w http.ResponseWriter, r *http.Request) (int64, bool) {
	var in struct {
		Version int64 `json:"version"`
	}

	if err := readJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err, nil)
		return 0, false
	}

	return in.Version, true
}

// writeFailed answers a write that stored nothing. A stale precondition also
// carries what is stored now, so the app can offer both versions: the event
// (eventID; null for none, as on a create) and each photo the error names.
func (s *Server) writeFailed(w http.ResponseWriter, r *http.Request, err error, eventID int64) {
	if !errors.Is(err, site.ErrStale) {
		s.apiFail(w, r, err, nil)
		return
	}

	var current *eventJSON

	if eventID != 0 {
		e, perr := s.cfg.Store.Event(r.Context(), eventID)
		if perr != nil {
			s.apiFail(w, r, perr, nil)
			return
		}

		current = new(s.eventJSON(e))
	}

	s.apiFail(w, r, err, map[string]any{"current": current, "photos": s.stalePhotos(r.Context(), err)})
}

// eventWritten answers a precondition write of the event at the request's
// path: the event, or what writeFailed says.
func (s *Server) eventWritten(w http.ResponseWriter, r *http.Request, e site.Event, err error, action string) {
	if err != nil {
		id, _ := pathID(r)
		s.writeFailed(w, r, err, id)

		return
	}

	// A published event's photos are wanted on the public pages now.
	var shas []string
	if e.Status == site.Published {
		for _, p := range e.Photos() {
			shas = append(shas, p.SHA256)
		}
	}

	s.Changed(shas...)
	s.audit(r, action, "event", e.ID, "title", e.Title, "status", e.Status)
	s.writeJSON(w, r, http.StatusOK, s.eventJSON(e))
}

// stalePhotos is each photo a conflict names, as stored now: the form's
// version of it is older, so "keep mine" needs its version and "take
// theirs" its description.
func (s *Server) stalePhotos(ctx context.Context, err error) []photoJSON {
	out := []photoJSON{}

	for _, leaf := range leaves(err) {
		var fe *site.FieldError
		if !errors.Is(leaf, site.ErrStale) || !errors.As(leaf, &fe) || fe.PhotoID == 0 {
			continue
		}

		if p, err := s.cfg.Store.Photo(ctx, fe.PhotoID); err == nil {
			out = append(out, s.photoJSON(p))
		}
	}

	return out
}

func (s *Server) copyEvent(w http.ResponseWriter, r *http.Request, src site.Event) {
	e, err := s.cfg.Store.CopyEvent(r.Context(), src.ID)
	if err != nil {
		s.apiFail(w, r, err, nil)
		return
	}

	s.Changed()
	s.audit(r, "event copied", "event", e.ID, "from", src.ID)
	s.writeJSON(w, r, http.StatusCreated, s.eventJSON(e))
}

func (s *Server) deleteEvent(w http.ResponseWriter, r *http.Request, e site.Event) {
	seen, ok := s.readSeen(w, r)
	if !ok {
		return
	}

	if err := s.cfg.Store.DeleteEvent(r.Context(), e.ID, seen); err != nil {
		s.writeFailed(w, r, err, e.ID)
		return
	}

	s.Changed()
	s.audit(r, "event deleted", "event", e.ID, "title", e.Title, "status", e.Status)
	w.WriteHeader(http.StatusNoContent)
}

// preview renders the unsaved form with the public pages' own builders, as
// the event's page or in the event list, without writing or keeping
// anything. It renders whatever the rules say: a draft is shown while it is
// being typed.
func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var in struct {
		View  string     `json:"view"`
		Event eventInput `json:"event"`
		// ID is the event being edited, 0 for a new one. With it, a
		// published event's frozen address is kept, and the list shows
		// the draft in its place rather than next to its saved self.
		ID int64 `json:"id"`
	}

	if err := readJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err, nil)
		return
	}

	if in.View != "page" && in.View != "list" {
		s.apiFail(w, r, fmt.Errorf("%w: view %q, want page or list", errBadRequest, in.View), nil)
		return
	}

	// The event first: deleted, its photos may be gone too, and the app
	// must hear the event is.
	var prev *site.Event
	if in.ID != 0 {
		p, err := s.cfg.Store.Event(ctx, in.ID)
		if err != nil {
			s.apiFail(w, r, err, nil)
			return
		}

		prev = &p
	}

	e, err := s.toEvent(ctx, in.Event, false)
	if err != nil {
		s.apiFail(w, r, err, nil)
		return
	}

	e = site.Apply(prev, e)

	st, err := s.site(ctx)
	if err != nil {
		s.apiFail(w, r, err, nil)
		return
	}

	st.Preview = true
	now := s.cfg.Now()

	var page *elem.Element

	if in.View == "page" {
		page = pages.Event(st, e, now)
	} else {
		events, err := s.cfg.Store.PublishedEvents(ctx)
		if err != nil {
			s.apiFail(w, r, err, nil)
			return
		}

		if e.ID != 0 {
			events = slices.DeleteFunc(events, func(o site.Event) bool { return o.ID == e.ID })
		}

		page = pages.Events(st, append(events, e), now)
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(asPreview(page, in.View).Render()))
}

// asPreview marks a page as the admin's preview and drops its scripts: the
// frame runs none, and a preview is not a visit to count.
func asPreview(page *elem.Element, view string) *elem.Element {
	if page.Attrs == nil {
		page.Attrs = map[string]string{}
	}

	page.Attrs["data-preview"] = view

	for _, n := range page.Children {
		if head, ok := n.(*elem.Element); ok && head.Tag == "head" {
			head.Children = slices.DeleteFunc(head.Children, func(c elem.Node) bool {
				el, ok := c.(*elem.Element)
				return ok && el.Tag == "script"
			})
		}
	}

	return page
}
