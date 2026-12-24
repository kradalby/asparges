package server

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kradalby/asparges/images"
	"github.com/kradalby/asparges/site"
	"github.com/kradalby/asparges/ui"
)

// storedPhoto adds a photo the way an upload leaves it.
func (a *adminFixture) storedPhoto(t *testing.T, c byte) site.Photo {
	t.Helper()

	p, _, err := a.store.AddPhoto(t.Context(), site.Photo{
		SHA256: strings.Repeat(string(c), 64), MIME: "image/jpeg", Width: 1600, Height: 1200,
	})
	require.NoError(t, err)

	return p
}

func ref(p site.Photo, alt string) map[string]any {
	return map[string]any{"id": p.ID, "alt": alt, "photographerId": nil, "version": p.Version}
}

// julemarked is the form for a complete event with its main photo.
func julemarked(main site.Photo) map[string]any {
	return map[string]any{
		"version": 0, "slug": "", "title": " Julemarked 2026 ", "summary": " Velkommen til årets julemarked.\n",
		"body": "## Når og hvor\n\nI Låven.", "start": "2026-11-14", "startTime": "12:00",
		"end": "2026-11-15", "endTime": "16:00", "extraDates": []string{}, "priceText": "Gratis",
		"ticketUrl": "", "showInMenu": true, "menuLabel": "Julemarked", "cancelled": false,
		"mainPhoto": ref(main, "Boder med julepynt i låven"), "extraPhotos": []any{},
	}
}

func TestAdminEventLifecycle(t *testing.T) {
	a := newAdmin(t, false)
	main := a.storedPhoto(t, 'a')

	rec := a.do(t, "POST", "/admin/api/events", req{body: julemarked(main)})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	e := decode[eventJSON](t, rec)
	require.Equal(t, "draft", e.Status)
	require.Equal(t, "Julemarked 2026", e.Title, "trimmed")
	require.Equal(t, "Velkommen til årets julemarked.", e.Summary, "trimmed: a blank one is none, and the page takes the body's")
	require.Equal(t, "julemarked-2026", e.Slug)
	require.Equal(t, "/arrangementer/2026/julemarked-2026", e.Path)
	require.Equal(t, "https://aspargesgaarden.no/arrangementer/2026/julemarked-2026", e.URL)
	require.Equal(t, "14.–15. november 2026 kl. 12.00–16.00 på Aspargesgården", e.DateText)
	require.Equal(t, "Boder med julepynt i låven", e.MainPhoto.Alt, "the form's alt text is stored with the event")
	require.Nil(t, e.PublishedAt)
	require.Equal(t, []string{}, e.ExtraDates)

	// A draft is not on the public site.
	require.Equal(t, http.StatusNotFound, a.get(t, e.Path).Code)

	rec = a.do(t, "POST", "/admin/api/events/"+itoa(e.ID)+"/publish", req{body: map[string]any{"version": e.Version}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	pub := decode[eventJSON](t, rec)
	require.Equal(t, "published", pub.Status)
	require.True(t, pub.SlugFrozen)
	require.Contains(t, a.images.enqueued, main.SHA256, "publishing asks for the photo's sizes")

	// The write is on the public pages at once: the kept list is dropped.
	page := a.get(t, e.Path)
	require.Equal(t, http.StatusOK, page.Code)
	require.Contains(t, page.Body.String(), "Julemarked 2026")
	require.Contains(t, a.get(t, "/arrangementer").Body.String(), "Julemarked 2026")
	require.Contains(t, a.get(t, "/").Body.String(), `href="/arrangementer/2026/julemarked-2026"`, "in the menu")

	lists := decode[map[string][]eventJSON](t, a.do(t, "GET", "/admin/api/events", req{}))
	require.Len(t, lists["upcoming"], 1)
	require.Empty(t, lists["drafts"])
	require.Empty(t, lists["past"])

	rec = a.do(t, "POST", "/admin/api/events/"+itoa(e.ID)+"/copy", req{})
	require.Equal(t, http.StatusCreated, rec.Code)

	cp := decode[eventJSON](t, rec)
	require.Equal(t, "draft", cp.Status)
	require.Empty(t, cp.Start)
	require.Empty(t, cp.Path, "no date, no address yet")
	require.Equal(t, main.ID, cp.MainPhoto.ID)

	rec = a.do(t, "POST", "/admin/api/events/"+itoa(e.ID)+"/unpublish", req{body: map[string]any{"version": pub.Version}})
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, http.StatusNotFound, a.get(t, e.Path).Code)
	hidden := decode[eventJSON](t, rec)

	require.Equal(t, http.StatusNoContent, a.do(t, "DELETE", "/admin/api/events/"+itoa(e.ID), req{body: map[string]any{"version": hidden.Version}}).Code)
	require.Equal(t, http.StatusNotFound, a.do(t, "GET", "/admin/api/events/"+itoa(e.ID), req{}).Code)
	require.Equal(t, http.StatusNotFound, a.do(t, "DELETE", "/admin/api/events/"+itoa(e.ID), req{}).Code)

	_, err := a.store.Photo(t.Context(), main.ID)
	require.NoError(t, err, "the photos stay")
}

func TestAdminEventLists(t *testing.T) {
	a := newAdmin(t, false)
	main := a.storedPhoto(t, 'a')
	ctx := t.Context()

	for _, e := range []site.Event{
		{Title: "Vårkonsert", Start: date("2026-05-19")},
		{Title: "Julemarked", Start: date("2026-11-14")},
	} {
		e.MainPhoto = &site.Photo{ID: main.ID, Alt: "Låven", Version: main.Version}
		e, err := a.store.CreateEvent(ctx, e)
		require.NoError(t, err)
		_, err = a.store.Publish(ctx, e.ID, e.Version)
		require.NoError(t, err)
	}

	older, err := a.store.CreateEvent(ctx, site.Event{Title: "Gammel kladd"})
	require.NoError(t, err)

	a.clock.set(a.clock.now().Add(time.Minute))
	_, err = a.store.CreateEvent(ctx, site.Event{})
	require.NoError(t, err)

	lists := decode[map[string][]eventJSON](t, a.do(t, "GET", "/admin/api/events", req{}))
	require.Equal(t, []string{"Julemarked"}, titles(lists["upcoming"]))
	require.Equal(t, []string{"Vårkonsert"}, titles(lists["past"]))
	require.True(t, lists["past"][0].IsOver)
	require.Equal(t, []string{"", older.Title}, titles(lists["drafts"]), "newest change first")
	require.False(t, lists["drafts"][0].IsOver, "an undated draft is not over")
}

func titles(events []eventJSON) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = e.Title
	}

	return out
}

func TestAdminEventRules(t *testing.T) {
	a := newAdmin(t, false)
	main := a.storedPhoto(t, 'a')
	extra := a.storedPhoto(t, 'b')

	tests := []struct {
		name   string
		mod    func(map[string]any)
		status int
		want   []problem
	}{
		{"empty draft is fine", func(f map[string]any) {
			for _, k := range []string{"title", "start", "startTime", "end", "endTime", "summary", "body"} {
				f[k] = ""
			}
			f["mainPhoto"] = nil
		}, http.StatusCreated, nil},
		{
			"ticket link", func(f map[string]any) { f["ticketUrl"] = "billetter.no/julemarked" },
			http.StatusUnprocessableEntity,
			[]problem{{Code: "ticket_url", Field: "ticketUrl"}},
		},
		{"every broken rule at once", func(f map[string]any) {
			f["startTime"], f["endTime"], f["slug"] = "25:00", "9", "admin"
		}, http.StatusUnprocessableEntity, []problem{
			{Code: "slug_reserved", Field: "slug"},
			{Code: "invalid_time", Field: "startTime"},
			{Code: "invalid_time", Field: "endTime"},
		}},
		{"dates", func(f map[string]any) {
			f["start"], f["end"], f["extraDates"] = "14.11.2026", "2026-02-30", []string{"x"}
		}, http.StatusUnprocessableEntity, []problem{
			{Code: "invalid_date", Field: "start"},
			{Code: "invalid_date", Field: "end"},
			{Code: "invalid_date", Field: "extraDates"},
		}},
		{
			"end before start", func(f map[string]any) { f["end"] = "2026-11-13" },
			http.StatusUnprocessableEntity,
			[]problem{{Code: "end_before_start", Field: "end"}},
		},
		{
			"mistyped end year", func(f map[string]any) { f["end"] = "2206-11-15" },
			http.StatusUnprocessableEntity,
			[]problem{{Code: "run_too_long", Field: "end"}},
		},
		{
			"end time before start time", func(f map[string]any) { f["end"], f["endTime"] = "", "11:00" },
			http.StatusUnprocessableEntity,
			[]problem{{Code: "end_before_start", Field: "endTime"}},
		},
		{
			"photo twice", func(f map[string]any) { f["extraPhotos"] = []any{ref(main, "x")} },
			http.StatusUnprocessableEntity,
			[]problem{{Code: "duplicate_photo", Field: "extraPhotos", PhotoID: main.ID}},
		},
		{
			"poster is the main photo", func(f map[string]any) { f["poster"] = ref(main, "x") },
			http.StatusUnprocessableEntity,
			[]problem{{Code: "duplicate_photo", Field: "poster", PhotoID: main.ID}},
		},
		{
			"unknown poster", func(f map[string]any) { f["poster"] = map[string]any{"id": 999, "alt": "x"} },
			http.StatusNotFound,
			[]problem{{Code: "not_found", Field: "poster", PhotoID: 999}},
		},
		{"unknown photos", func(f map[string]any) {
			f["mainPhoto"] = map[string]any{"id": 999, "alt": "x"}
			f["extraPhotos"] = []any{ref(extra, "y"), map[string]any{"id": extra.ID, "alt": "y", "photographerId": 77}}
		}, http.StatusNotFound, []problem{
			{Code: "not_found", Field: "mainPhoto", PhotoID: 999},
			{Code: "not_found", Field: "extraPhotos", PhotoID: extra.ID},
		}},
		{"not JSON", nil, http.StatusBadRequest, []problem{{Code: "bad_request"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var body any = "{"
			if tt.mod != nil {
				f := julemarked(main)
				tt.mod(f)
				body = f
			}

			rec := a.do(t, "POST", "/admin/api/events", req{body: body})
			require.Equal(t, tt.status, rec.Code, rec.Body.String())

			if tt.want != nil {
				require.Equal(t, tt.want, errorsOf(t, rec))
			}
		})
	}
}

func TestAdminPublishRules(t *testing.T) {
	a := newAdmin(t, false)
	extra := a.storedPhoto(t, 'b')

	f := julemarked(extra)
	f["title"], f["start"], f["end"], f["mainPhoto"] = "", "", "", nil
	f["extraPhotos"] = []any{ref(extra, "")}

	e := decode[eventJSON](t, a.do(t, "POST", "/admin/api/events", req{body: f}))

	rec := a.do(t, "POST", "/admin/api/events/"+itoa(e.ID)+"/publish", req{body: map[string]any{"version": e.Version}})
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Equal(t, []problem{
		{Code: "title_required", Field: "title"},
		{Code: "start_required", Field: "start"},
		{Code: "slug_required", Field: "slug"},
		{Code: "main_photo_required", Field: "mainPhoto"},
		{Code: "alt_required", Field: "extraPhotos", PhotoID: extra.ID},
	}, errorsOf(t, rec))

	// A published event cannot be edited into one that could not be.
	main := a.storedPhoto(t, 'a')
	e = decode[eventJSON](t, a.do(t, "POST", "/admin/api/events", req{body: julemarked(main)}))
	e = decode[eventJSON](t, a.do(t, "POST", "/admin/api/events/"+itoa(e.ID)+"/publish", req{body: map[string]any{"version": e.Version}}))

	edit := julemarked(main)
	edit["version"], edit["title"], edit["slug"] = e.Version, "", "nytt-navn"
	rec = a.do(t, "PUT", "/admin/api/events/"+itoa(e.ID), req{body: edit})
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Equal(t, []problem{{Code: "slug_frozen", Field: "slug"}}, errorsOf(t, rec))

	edit["slug"] = e.Slug
	rec = a.do(t, "PUT", "/admin/api/events/"+itoa(e.ID), req{body: edit})
	require.Equal(t, []problem{{Code: "title_required", Field: "title"}}, errorsOf(t, rec))
}

// Sharpness only ever warns: an event whose photos are soft, or carry a crop
// under today's floor, is saved and published, and its page still shows.
func TestAdminPhotoQualityNeverBlocks(t *testing.T) {
	a := newAdmin(t, false)
	main := a.storedPhoto(t, 'a')
	_, err := a.store.SetCrops(t.Context(), main.ID, map[images.Kind]images.Rect{
		images.Card:   {X: 0, Y: 0, W: 500, H: 625},
		images.Banner: {X: 0, Y: 0, W: 700, H: 394},
	})
	require.NoError(t, err)

	e := decode[eventJSON](t, a.do(t, "POST", "/admin/api/events", req{body: julemarked(main)}))
	require.True(t, e.MainPhoto.Quality["card"].Soft)

	rec := a.do(t, "POST", "/admin/api/events/"+itoa(e.ID)+"/publish", req{body: map[string]any{"version": e.Version}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	edit := julemarked(main)
	edit["version"], edit["slug"], edit["summary"] = decode[eventJSON](t, rec).Version, e.Slug, "Ny tekst."
	rec = a.do(t, "PUT", "/admin/api/events/"+itoa(e.ID), req{body: edit})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	stored, err := a.store.Photo(t.Context(), main.ID)
	require.NoError(t, err)
	require.Equal(t, images.Rect{X: 0, Y: 0, W: 700, H: 394}, stored.Crops[images.Banner], "a text edit leaves the crops alone")

	page := a.get(t, e.Path)
	require.Equal(t, http.StatusOK, page.Code)
	require.Contains(t, page.Body.String(), "/banner-", "the banner under the floor is drawn, soft")
	require.NotContains(t, page.Body.String(), "/full-", "never the whole photo in its place")
	require.Contains(t, a.get(t, "/arrangementer").Body.String(), "/card-", "the soft card is drawn")
}

// The overview reads each photo's files once, however many events share it.
func TestAdminEventListStatsEachPhotoOnce(t *testing.T) {
	a := newAdmin(t, false)
	main := a.storedPhoto(t, 'a')

	e := decode[eventJSON](t, a.do(t, "POST", "/admin/api/events", req{body: julemarked(main)}))
	for range 2 {
		require.Equal(t, http.StatusCreated, a.do(t, "POST", "/admin/api/events/"+itoa(e.ID)+"/copy", req{}).Code)
	}

	a.photos.mu.Lock()
	a.photos.asked = 0
	a.photos.mu.Unlock()

	list := decode[map[string][]eventJSON](t, a.do(t, "GET", "/admin/api/events", req{}))
	require.Len(t, list["drafts"], 3)
	require.Equal(t, 1, a.photos.asked)
}

// Two editors: a write made against an old version is refused with the
// stored one, so neither loses what they typed.
func TestAdminEventConflict(t *testing.T) {
	a := newAdmin(t, false)
	main := a.storedPhoto(t, 'a')

	e := decode[eventJSON](t, a.do(t, "POST", "/admin/api/events", req{body: julemarked(main)}))
	loaded := e.Version

	// In the same second: the clock is no version.
	theirs := julemarked(main)
	theirs["version"], theirs["priceText"] = loaded, "Kr 50,-"
	rec := a.do(t, "PUT", "/admin/api/events/"+itoa(e.ID), req{body: theirs})
	require.Equal(t, http.StatusOK, rec.Code)

	current := decode[eventJSON](t, rec)

	for _, w := range []struct{ method, path string }{
		{"PUT", "/admin/api/events/" + itoa(e.ID)},
		{"POST", "/admin/api/events/" + itoa(e.ID) + "/publish"},
		{"POST", "/admin/api/events/" + itoa(e.ID) + "/unpublish"},
		{"DELETE", "/admin/api/events/" + itoa(e.ID)},
	} {
		for _, seen := range []any{loaded, 0, nil} {
			mine := julemarked(main)
			mine["version"], mine["priceText"] = seen, "Kr 100,-"

			rec := a.do(t, w.method, w.path, req{body: mine})
			require.Equal(t, http.StatusConflict, rec.Code, "%s %s with %v", w.method, w.path, seen)

			got := decode[struct {
				Errors  []problem `json:"errors"`
				Current eventJSON `json:"current"`
			}](t, rec)
			require.Equal(t, []problem{{Code: "conflict"}}, got.Errors)
			require.Equal(t, current, got.Current)
		}
	}

	// Keep mine: send again with theirs as the version seen.
	mine := julemarked(main)
	mine["version"], mine["priceText"] = current.Version, "Kr 100,-"
	rec = a.do(t, "PUT", "/admin/api/events/"+itoa(e.ID), req{body: mine})
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "Kr 100,-", decode[eventJSON](t, rec).PriceText)
}

// A copy shares its photos with the original. A form that loaded a photo
// before someone described it in the other event gets a conflict naming the
// photo, not a silent revert.
func TestAdminEventPhotoConflict(t *testing.T) {
	a := newAdmin(t, false)
	main := a.storedPhoto(t, 'a')

	orig := decode[eventJSON](t, a.do(t, "POST", "/admin/api/events", req{body: julemarked(main)}))
	cp := decode[eventJSON](t, a.do(t, "POST", "/admin/api/events/"+itoa(orig.ID)+"/copy", req{}))
	loaded := cp.MainPhoto.Version
	require.NotZero(t, loaded)

	theirs := julemarked(main)
	theirs["version"] = orig.Version
	theirs["mainPhoto"] = map[string]any{"id": main.ID, "alt": "Boder med julepynt", "photographerId": nil, "version": loaded}
	rec := a.do(t, "PUT", "/admin/api/events/"+itoa(orig.ID), req{body: theirs})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	described := decode[eventJSON](t, rec).MainPhoto

	mine := julemarked(main)
	mine["version"], mine["start"], mine["end"] = cp.Version, "2027-11-13", "2027-11-14"
	mine["mainPhoto"] = map[string]any{"id": main.ID, "alt": "Boder i låven", "photographerId": nil, "version": loaded}
	rec = a.do(t, "PUT", "/admin/api/events/"+itoa(cp.ID), req{body: mine})
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())

	got := decode[struct {
		Errors  []problem   `json:"errors"`
		Current eventJSON   `json:"current"`
		Photos  []photoJSON `json:"photos"`
	}](t, rec)
	require.Equal(t, []problem{{Code: "conflict", Field: "mainPhoto", PhotoID: main.ID}}, got.Errors)
	require.Equal(t, cp.ID, got.Current.ID)
	require.Equal(t, []photoJSON{*described}, got.Photos)

	// Keep mine: the photo's version from the conflict.
	mine["mainPhoto"].(map[string]any)["version"] = got.Photos[0].Version
	rec = a.do(t, "PUT", "/admin/api/events/"+itoa(cp.ID), req{body: mine})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "Boder i låven", decode[eventJSON](t, rec).MainPhoto.Alt)
}

// A photo she did not describe is sent by id alone: a change made to it
// elsewhere since she loaded it is no conflict, and stays.
func TestAdminEventPhotoByIDKeepsStoredWords(t *testing.T) {
	a := newAdmin(t, false)
	main := a.storedPhoto(t, 'a')

	e := decode[eventJSON](t, a.do(t, "POST", "/admin/api/events", req{body: julemarked(main)}))

	rec := a.do(t, "PUT", "/admin/api/photos/"+itoa(main.ID), req{body: map[string]any{
		"alt": "Boder med julepynt", "caption": "Fra i fjor", "photographerId": nil, "version": e.MainPhoto.Version,
	}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	form := julemarked(main)
	form["version"], form["title"] = e.Version, "Julemarked"
	form["mainPhoto"] = map[string]any{"id": main.ID}
	rec = a.do(t, "PUT", "/admin/api/events/"+itoa(e.ID), req{body: form})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	got := decode[eventJSON](t, rec)
	require.Equal(t, "Julemarked", got.Title)
	require.Equal(t, []string{"Boder med julepynt", "Fra i fjor"}, []string{got.MainPhoto.Alt, got.MainPhoto.Caption})
}

// A new event can conflict only on a photo it shares; the answer has no
// stored event, and the photos as stored, as every conflict does: each
// stale one, so one question settles them all.
func TestAdminCreatePhotoConflict(t *testing.T) {
	a := newAdmin(t, false)
	main, extra := a.storedPhoto(t, 'a'), a.storedPhoto(t, 'b')

	form := julemarked(main)
	form["mainPhoto"] = map[string]any{"id": main.ID, "alt": "Boder", "photographerId": nil, "version": main.Version}
	form["extraPhotos"] = []any{map[string]any{"id": extra.ID, "alt": "Fjøset", "photographerId": nil, "version": extra.Version}}
	require.Equal(t, http.StatusCreated, a.do(t, "POST", "/admin/api/events", req{body: form}).Code)

	form["mainPhoto"] = map[string]any{"id": main.ID, "alt": "Låven", "photographerId": nil, "version": main.Version}
	form["extraPhotos"] = []any{map[string]any{"id": extra.ID, "alt": "Boder i fjøset", "photographerId": nil, "version": extra.Version}}
	form["start"], form["end"] = "2027-11-13", "2027-11-14"
	rec := a.do(t, "POST", "/admin/api/events", req{body: form})
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())

	got := decode[struct {
		Errors  []problem   `json:"errors"`
		Current *eventJSON  `json:"current"`
		Photos  []photoJSON `json:"photos"`
	}](t, rec)
	require.Equal(t, []problem{
		{Code: "conflict", Field: "mainPhoto", PhotoID: main.ID},
		{Code: "conflict", Field: "extraPhotos", PhotoID: extra.ID},
	}, got.Errors)
	require.Contains(t, rec.Body.String(), `"current":null`)
	require.Len(t, got.Photos, 2)
	require.Equal(t, []string{"Boder", "Fjøset"}, []string{got.Photos[0].Alt, got.Photos[1].Alt})
}

// While the address field is empty, a corrected title moves the address, so
// a typo never becomes it; any address she types is hers, the title's too.
func TestAdminDraftSlugFollowsTheTitle(t *testing.T) {
	a := newAdmin(t, false)

	form := map[string]any{"version": 0, "slug": "", "title": "Julemarkd", "start": "2026-11-14"}
	e := decode[eventJSON](t, a.do(t, "POST", "/admin/api/events", req{body: form}))
	require.Equal(t, "julemarkd", e.Slug)
	require.True(t, e.SlugFromTitle)

	form["version"], form["title"] = e.Version, "Julemarked"
	e = decode[eventJSON](t, a.do(t, "PUT", "/admin/api/events/"+itoa(e.ID), req{body: form}))
	require.Equal(t, "/arrangementer/2026/julemarked", e.Path)

	form["version"], form["slug"] = e.Version, e.Slug
	e = decode[eventJSON](t, a.do(t, "PUT", "/admin/api/events/"+itoa(e.ID), req{body: form}))
	require.False(t, e.SlugFromTitle, "the title's, typed, is hers")

	form["version"], form["slug"] = e.Version, "jul"
	e = decode[eventJSON](t, a.do(t, "PUT", "/admin/api/events/"+itoa(e.ID), req{body: form}))
	require.Equal(t, "jul", e.Slug)
	require.False(t, e.SlugFromTitle, "one she typed is hers")
}

func TestAdminEventPosterAndCaptions(t *testing.T) {
	a := newAdmin(t, false)
	main, extra, poster := a.storedPhoto(t, 'a'), a.storedPhoto(t, 'b'), a.storedPhoto(t, 'c')

	form := julemarked(main)
	captioned := ref(extra, "Boder i fjøset")
	captioned["caption"] = "Fjøset fylt av boder"
	form["extraPhotos"] = []any{captioned}
	form["poster"] = ref(poster, "Plakat for julemarkedet 14.–15. november")

	e := decode[eventJSON](t, a.do(t, "POST", "/admin/api/events", req{body: form}))
	require.Equal(t, poster.ID, e.Poster.ID)
	require.Equal(t, "Plakat for julemarkedet 14.–15. november", e.Poster.Alt)
	require.Equal(t, "Fjøset fylt av boder", e.ExtraPhotos[0].Caption)

	// An older form, without captions or a poster.
	delete(captioned, "caption")
	delete(form, "poster")
	form["version"] = e.Version
	e = decode[eventJSON](t, a.do(t, "PUT", "/admin/api/events/"+itoa(e.ID), req{body: form}))
	require.Equal(t, "Fjøset fylt av boder", e.ExtraPhotos[0].Caption, "left out, the caption is kept")
	require.Nil(t, e.Poster)

	// A poster set in one tab is not dropped by a save from a tab that
	// loaded the event before it.
	stale := e.Version
	stored, err := a.store.Photo(t.Context(), poster.ID)
	require.NoError(t, err)
	form["version"], form["poster"] = stale, ref(stored, "Plakat")
	require.NotNil(t, decode[eventJSON](t, a.do(t, "PUT", "/admin/api/events/"+itoa(e.ID), req{body: form})).Poster)

	delete(form, "poster")
	rec := a.do(t, "PUT", "/admin/api/events/"+itoa(e.ID), req{body: form})
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Equal(t, poster.ID, decode[struct {
		Current eventJSON `json:"current"`
	}](t, rec).Current.Poster.ID)
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }

func (a *adminFixture) preview(t *testing.T, view string, form map[string]any, id int64) (int, string) {
	t.Helper()

	body := map[string]any{"view": view, "event": form}
	if id != 0 {
		body["id"] = id
	}

	rec := a.do(t, "POST", "/admin/api/preview", req{body: body})

	return rec.Code, rec.Body.String()
}

// A draft is shown while it is being typed: no title, no date, no photo,
// no alt text, a time half written.
func TestAdminPreviewIncompleteDraft(t *testing.T) {
	a := newAdmin(t, false)
	main := a.storedPhoto(t, 'a')

	empty := julemarked(main)
	for _, k := range []string{"title", "start", "startTime", "end", "endTime", "summary", "body"} {
		empty[k] = ""
	}
	empty["mainPhoto"] = nil

	half := julemarked(main)
	half["startTime"], half["end"], half["mainPhoto"] = "1", "2026-11-3", ref(main, "")

	// Every day from year 1, were the page's structured data built.
	endOnly := julemarked(main)
	endOnly["start"], endOnly["end"] = "", "2026-11-15"

	for name, form := range map[string]map[string]any{"empty": empty, "half typed": half, "end only": endOnly} {
		for _, view := range []string{"page", "list"} {
			t.Run(name+" "+view, func(t *testing.T) {
				code, html := a.preview(t, view, form, 0)
				require.Equal(t, http.StatusOK, code, html)
				require.True(t, strings.HasPrefix(html, "<!DOCTYPE html>"))
				require.Contains(t, html, `data-preview="`+view+`"`)
				require.NotContains(t, html, "<script", "the frame runs no scripts, and a preview is no visit")
			})
		}
	}

	// Nothing is written or kept.
	events, err := a.store.Events(t.Context())
	require.NoError(t, err)
	require.Empty(t, events)
}

func TestAdminPreviewIsThePage(t *testing.T) {
	a := newAdmin(t, false)
	main := a.storedPhoto(t, 'a')

	code, html := a.preview(t, "page", julemarked(main), 0)
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, html, ">Julemarked 2026</h1>")
	require.Contains(t, html, "14.–15. november 2026 kl. 12.00–16.00 på Aspargesgården")
	require.Contains(t, html, `alt="Boder med julepynt i låven"`, "the form's alt text, not the stored one")
	require.Contains(t, html, "/"+main.SHA256+"/", "its stored photo, by the stored crops")
}

func TestAdminPreviewList(t *testing.T) {
	a := newAdmin(t, false)
	main := a.storedPhoto(t, 'a')

	// Published, upcoming: the draft of an edit replaces it in the list.
	pub := decode[eventJSON](t, a.do(t, "POST", "/admin/api/events", req{body: julemarked(main)}))
	pub = decode[eventJSON](t, a.do(t, "POST", "/admin/api/events/"+itoa(pub.ID)+"/publish", req{body: map[string]any{"version": pub.Version}}))

	edit := julemarked(main)
	edit["title"] = "Julemarked med nytt navn"
	_, html := a.preview(t, "list", edit, pub.ID)
	require.Contains(t, html, "Julemarked med nytt navn")
	require.NotContains(t, html, ">Julemarked 2026<")
	require.Contains(t, html, `href="`+pub.Path+`"`, "the frozen address, not one from the new title")

	// A new, undated draft comes first among what is coming.
	fresh := julemarked(main)
	fresh["title"], fresh["start"], fresh["end"] = "Påskemarked", "", ""
	_, html = a.preview(t, "list", fresh, 0)
	require.Less(t, strings.Index(html, "Påskemarked"), strings.Index(html, "Julemarked 2026"))
	require.NotContains(t, html, "Tidligere arrangementer")
}

func TestAdminPreviewRefused(t *testing.T) {
	a := newAdmin(t, false)

	rec := a.do(t, "POST", "/admin/api/preview", req{body: "{"})
	require.Equal(t, http.StatusBadRequest, rec.Code)

	rec = a.do(t, "POST", "/admin/api/preview", req{body: map[string]any{"view": "poster", "event": map[string]any{}}})
	require.Equal(t, http.StatusBadRequest, rec.Code)

	rec = a.do(t, "POST", "/admin/api/preview", req{body: map[string]any{
		"view": "page", "event": map[string]any{"mainPhoto": map[string]any{"id": 42, "alt": "x"}},
	}})
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.Equal(t, []problem{{Code: "not_found", Field: "mainPhoto", PhotoID: 42}}, errorsOf(t, rec))

	// A deleted event is said first, though its photo went with it: the
	// app then says the event was deleted, not that the preview failed.
	rec = a.do(t, "POST", "/admin/api/preview", req{body: map[string]any{
		"view": "page", "id": 7, "event": map[string]any{"mainPhoto": map[string]any{"id": 42, "alt": "x"}},
	}})
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.Equal(t, []problem{{Code: "not_found"}}, errorsOf(t, rec))
}

// assetRE finds what a page loads: images and sources, and its <link>s
// (stylesheet, fonts, icons). Anchors are followed, not loaded.
var assetRE = regexp.MustCompile(`(?:src|srcset)="([^"]+)"|<link [^>]*href="([^"]+)"`)

// The admin shows the preview in <iframe srcdoc sandbox="allow-same-origin">:
// the frame takes the admin's address and policy. Every stylesheet, font,
// icon and photo it names must load from the admin's own origin, which the
// admin listener serves (/static/, /img/), and the admin's policy allows
// nothing else.
func TestAdminPreviewLoadsUnderTheAdminPolicy(t *testing.T) {
	a := newAdmin(t, true)
	main := a.storedPhoto(t, 'a')
	// With analytics on: the preview still carries no tracker.
	a.srv.umami = ui.Umami{SiteID: "11111111-2222-4333-8444-555555555555", Domain: "127.0.0.1"}

	rec := a.do(t, "POST", "/admin/api/preview", req{
		from: "127.0.0.1:5000", host: "127.0.0.1:8090",
		body: map[string]any{"view": "page", "event": julemarked(main)},
	})
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, ui.AdminCSP(), rec.Header().Get("Content-Security-Policy"))
	require.NotContains(t, ui.AdminCSP(), "http", "the admin allows no outside origin")
	require.NotContains(t, rec.Body.String(), ui.UmamiOrigin)

	var loads []string

	for _, m := range assetRE.FindAllStringSubmatch(rec.Body.String(), -1) {
		for c := range strings.SplitSeq(m[1]+m[2], ",") {
			u, _, _ := strings.Cut(strings.TrimSpace(c), " ")
			loads = append(loads, u)
		}
	}

	for _, u := range loads {
		if strings.HasPrefix(u, "https://aspargesgaarden.no/") {
			continue // the canonical address, which is not loaded
		}

		require.Regexp(t, `^/(static|img)/`, u)
		require.Equal(t, http.StatusOK, a.get(t, u).Code, u)
	}

	require.Contains(t, strings.Join(loads, " "), "/static/site.css")
	require.Contains(t, strings.Join(loads, " "), "/img/")
}
