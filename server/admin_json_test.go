package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kradalby/asparges/images"
	"github.com/kradalby/asparges/site"
)

// A body is one JSON object: null would decode as an empty one and clear
// every field it leaves out, and a second value would be taken unread.
func TestReadJSON(t *testing.T) {
	for _, tt := range []struct {
		body string
		ok   bool
	}{
		{`{"alt": "Låven"}`, true},
		{" {\"alt\": \"Låven\"}\n", true},
		{"null", false},
		{"[]", false},
		{`"Låven"`, false},
		{`{"alt": "Låven"} {"alt": ""}`, false},
		{`{"alt": "Låven"}}`, false},
		{`{"alt": "Låven"}x`, false},
	} {
		r := httptest.NewRequest(http.MethodPut, "/admin/api/photos/1", strings.NewReader(tt.body))
		r.Header.Set("Content-Type", "application/json")

		var in struct {
			Alt string `json:"alt"`
		}

		err := readJSON(httptest.NewRecorder(), r, &in)
		if tt.ok {
			require.NoError(t, err, tt.body)
			require.Equal(t, "Låven", in.Alt)
		} else {
			require.ErrorIs(t, err, errBadRequest, tt.body)
		}
	}
}

func TestProblems(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
		want   []problem
	}{
		{"not found", fmt.Errorf("event 4: %w", site.ErrNotFound), http.StatusNotFound, []problem{{Code: "not_found"}}},
		{"bad body", fmt.Errorf("%w: unexpected EOF", errBadRequest), http.StatusBadRequest, []problem{{Code: "bad_request"}}},
		{"stale", fmt.Errorf("x: %w", site.ErrStale), http.StatusConflict, []problem{{Code: "conflict"}}},
		{
			"every publish rule, with fields",
			site.Event{Status: site.Published, ExtraPhotos: []site.Photo{{ID: 13}}}.Validate(),
			http.StatusUnprocessableEntity,
			[]problem{
				{Code: "title_required", Field: "title"},
				{Code: "start_required", Field: "start"},
				{Code: "slug_required", Field: "slug"},
				{Code: "main_photo_required", Field: "mainPhoto"},
				{Code: "alt_required", Field: "extraPhotos", PhotoID: 13},
			},
		},
		{
			"wrapped join",
			fmt.Errorf("saving: %w", errors.Join(
				&site.FieldError{Field: site.FieldStartTime, Err: site.ErrInvalidTime},
				&site.FieldError{Field: site.FieldEnd, Err: site.ErrEndBeforeStart},
			)),
			http.StatusUnprocessableEntity,
			[]problem{{Code: "invalid_time", Field: "startTime"}, {Code: "end_before_start", Field: "end"}},
		},
		{
			"photographer rules take their own field",
			errors.Join(site.ErrPhotographerName, fmt.Errorf("%w: %q", site.ErrPhotographerURL, "x")),
			http.StatusUnprocessableEntity,
			[]problem{{Code: "photographer_name_required", Field: "name"}, {Code: "photographer_url", Field: "url"}},
		},
		{"name taken", site.ErrPhotographerTaken, http.StatusConflict, []problem{{Code: "photographer_name_taken", Field: "name"}}},
		{"in use", site.ErrPhotoInUse, http.StatusConflict, []problem{{Code: "photo_in_use"}}},
		{
			"crops by kind",
			errors.Join(
				&site.FieldError{Field: "card", Err: images.ErrCropAspect},
				&site.FieldError{Field: "share", Err: images.ErrTooSmall},
				&site.FieldError{Field: "banner", Err: images.ErrCropOutside},
				&bodyError{key: "full", err: images.ErrKind},
			),
			http.StatusUnprocessableEntity,
			[]problem{
				{Code: "crop_aspect", Field: "card"},
				{Code: "crop_too_small", Field: "share"},
				{Code: "crop_outside", Field: "banner"},
				{Code: "crop_kind", Field: "full"},
			},
		},
		{
			"unknown photo on an event",
			&site.FieldError{Field: site.FieldMainPhoto, PhotoID: 12, Err: site.ErrNotFound},
			http.StatusNotFound,
			[]problem{{Code: "not_found", Field: "mainPhoto", PhotoID: 12}},
		},
		// The database's words never reach the app, even next to a rule.
		{"internal", errors.New("database is locked"), http.StatusInternalServerError, []problem{{Code: "internal"}}},
		{
			"internal beside a rule",
			errors.Join(site.ErrTitleRequired, errors.New("disk full")),
			http.StatusInternalServerError,
			[]problem{{Code: "internal"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, got := problems(tt.err)
			require.Equal(t, tt.status, status)
			require.Equal(t, tt.want, got)
		})
	}
}

// The app knows only the words docs/admin-api.md lists: every code the
// server can send, and every field it names, must be there.
func TestEveryCodeAndFieldIsDocumented(t *testing.T) {
	doc, err := os.ReadFile("../docs/admin-api.md")
	require.NoError(t, err)

	words := []string{codeInternal, codeNotFound, codeForbidden, codeWrongHost, codeCrossOrigin, codeTooLarge}
	for _, c := range codes {
		words = append(words, c.code)
		if c.field != "" {
			words = append(words, c.field)
		}
	}

	for _, r := range reasons {
		words = append(words, r.code)
	}

	for _, f := range fields {
		words = append(words, f)
	}

	words = append(words, statePreparing, stateReady, stateFailed, "photographerId")

	for _, w := range words {
		require.Contains(t, string(doc), "`"+w+"`", "%q is not in docs/admin-api.md", w)
	}
}

// Each site rule's field reaches the app by its API name, never by a name
// site happens to use.
func TestEverySiteFieldHasAnAPIName(t *testing.T) {
	for _, f := range []site.Field{
		site.FieldTitle, site.FieldSlug, site.FieldStart, site.FieldStartTime, site.FieldEnd,
		site.FieldEndTime, site.FieldExtraDates, site.FieldTicketURL, site.FieldMainPhoto,
		site.FieldExtraPhotos, site.FieldAlt,
		site.Field(images.Card), site.Field(images.Banner), site.Field(images.Share),
	} {
		require.NotEmpty(t, fields[f], "site field %q", f)
	}
}

func TestInternalErrorsStayInTheLog(t *testing.T) {
	a := newAdmin(t, false)

	rec := httptest.NewRecorder()
	a.srv.apiFail(rec, httptest.NewRequestWithContext(t.Context(), "GET", "/admin/api/events", nil),
		fmt.Errorf("listing events: %w", errors.New("SQL logic error: no such table: events")), nil)

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.JSONEq(t, `{"errors":[{"code":"internal"}]}`, rec.Body.String())
	require.Contains(t, a.logs.String(), "no such table", "the cause is in the log")
}

// The admin API has three sides: these handlers, the examples in
// docs/admin-api.md, and the app's decoders. The handlers' JSON must have
// the examples' keys, and the app decodes the examples (ApiExamples.elm,
// written here), so a name changed on one side alone fails.
const elmExamples = "../elm/admin/tests/ApiExamples.elm"

// docExamples is the first JSON example under each heading of
// docs/admin-api.md, by heading, with the placeholders the document puts
// for nested types filled in.
func docExamples(t *testing.T) map[string]string {
	t.Helper()

	doc, err := os.ReadFile("../docs/admin-api.md")
	require.NoError(t, err)

	block := regexp.MustCompile("(?s)```json\n(.*?)```")
	out := map[string]string{}

	for _, sec := range regexp.MustCompile(`(?m)^#+ `).Split(string(doc), -1) {
		heading, body, _ := strings.Cut(sec, "\n")
		if m := block.FindStringSubmatch(body); m != nil {
			out[heading] = m[1]
		}
	}

	out["Photo"] = strings.Replace(out["Photo"], `"status": PhotoStatus`, `"status": `+out["PhotoStatus"], 1)
	out["Event"] = strings.Replace(out["Event"], `{ "...": "Photo" }`, out["Photo"], 1)

	for _, name := range []string{"Photo", "PhotoStatus", "Photographer", "Event", "EventInput"} {
		require.True(t, json.Valid([]byte(out[name])), "the %s example is not JSON:\n%s", name, out[name])
	}

	return out
}

// keys lists every object key in v by its path, array elements as "[]".
func keys(v any) []string {
	out := map[string]bool{}

	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, x := range v {
				out[prefix+k] = true
				walk(prefix+k+".", x)
			}
		case []any:
			for _, x := range v {
				walk(prefix+"[].", x)
			}
		}
	}
	walk("", v)

	return slices.Sorted(maps.Keys(out))
}

func keysOf(t *testing.T, s string) []string {
	t.Helper()

	var v any
	require.NoError(t, json.Unmarshal([]byte(s), &v))

	return keys(v)
}

func TestAdminJSONMatchesTheDocs(t *testing.T) {
	ex := docExamples(t)
	a := newAdmin(t, false)
	ctx := t.Context()

	ola, err := a.store.CreatePhotographer(ctx, site.Photographer{Name: "Ola Nordmann", URL: "https://example.no"})
	require.NoError(t, err)

	main := a.storedPhoto(t, 'a')
	in := julemarked(main)
	in["mainPhoto"].(map[string]any)["photographerId"] = ola.ID //nolint:forcetypeassert // ref builds it

	rec := a.do(t, "POST", "/admin/api/events", req{body: in})
	require.Equal(t, 201, rec.Code, rec.Body.String())

	var event map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &event))

	photo := event["mainPhoto"].(map[string]any) //nolint:forcetypeassert // the event has one

	require.Equal(t, keysOf(t, ex["Event"]), keys(event), "Event")
	require.Equal(t, keysOf(t, ex["Photo"]), keys(photo), "Photo")
	require.Equal(t, keysOf(t, ex["PhotoStatus"]), keys(photo["status"]), "PhotoStatus")
	require.Equal(t, keysOf(t, ex["Photographer"]), keys(photo["photographer"]), "Photographer")

	input, err := json.Marshal(eventInput{MainPhoto: &photoRefJSON{}, ExtraPhotos: []photoRefJSON{{}}})
	require.NoError(t, err)
	require.Equal(t, keysOf(t, ex["EventInput"]), keysOf(t, string(input)), "EventInput")

	elm := elmModule(t, ex)
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		require.NoError(t, os.WriteFile(elmExamples, []byte(elm), 0o600))
		return
	}

	got, err := os.ReadFile(elmExamples)
	require.NoError(t, err)
	require.Equal(t, elm, string(got), "%s is behind docs/admin-api.md: UPDATE_GOLDEN=1 go test ./server", elmExamples)
}

// elmModule is ApiExamples.elm: the examples as Elm strings, laid out as
// elm-format leaves them.
func elmModule(t *testing.T, ex map[string]string) string {
	t.Helper()

	var b strings.Builder

	b.WriteString("module ApiExamples exposing (event, eventInput, photo)\n\n" +
		"{-| The JSON examples of docs/admin-api.md, which the app must decode. The\n" +
		"server's tests write this file: `UPDATE_GOLDEN=1 go test ./server`.\n-}\n")

	for _, name := range []string{"event", "eventInput", "photo"} {
		var c bytes.Buffer
		require.NoError(t, json.Compact(&c, []byte(ex[strings.ToUpper(name[:1])+name[1:]])))

		b.WriteString("\n\n" + name + " : String\n" + name + " =\n    \"\"\"" +
			strings.ReplaceAll(c.String(), `\`, `\\`) + "\"\"\"\n")
	}

	return b.String()
}
