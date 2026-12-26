package booking

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCalDAV(t *testing.T) {
	dir := t.TempDir()
	const open = `<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">`
	const closeTag = `</D:multistatus>`
	entry := func(data string) string {
		return `<D:response><D:propstat><D:prop><C:calendar-data><![CDATA[` + data + `]]></C:calendar-data></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>`
	}
	repeats, err := os.ReadFile("testdata/google-repeats.ics")
	require.NoError(t, err)
	body := open + entry(string(repeats)) + entry(feed("UID:weekend\nDTSTART:20270813T080000Z\nDTEND:20270815T150000Z")) + closeTag
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect/" {
			http.Redirect(w, r, "/bookings/", http.StatusTemporaryRedirect)
			return
		}
		assert.Equal(t, "REPORT", r.Method)
		assert.Equal(t, "/bookings/", r.URL.Path)
		assert.Equal(t, "1", r.Header.Get("Depth"))
		user, pass, ok := r.BasicAuth()
		assert.True(t, ok)
		assert.Equal(t, "reader", user)
		assert.Equal(t, "demo", pass)
		query, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Contains(t, string(query), "RECURRENCE-ID")
		assert.NotContains(t, string(query), "SUMMARY")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	path := filepath.Join(dir, "login")
	cfg := Config{Client: server.Client(), Path: filepath.Join(dir, FileName), Now: func() time.Time { return lo }}
	require.NoError(t, os.WriteFile(path, []byte(`{"url":"`+server.URL+`/bookings/","username":"reader","password":"demo"}`), 0o600))
	require.NoError(t, cfg.UseCalDAV(path))
	f := Open(cfg)
	result, err := f.refresh(t.Context())
	require.NoError(t, err)
	require.Equal(t, resultOK, result)
	for _, view := range []*Feed{f, Open(cfg)} {
		assert.True(t, view.days[day("2027-08-14")])
		assert.False(t, view.days[day("2027-03-26")])
		assert.True(t, view.days[day("2027-03-27")])
		assert.False(t, view.days[day("2027-07-10")])
	}
	for _, broken := range []string{
		strings.TrimSuffix(body, closeTag),
		strings.Replace(body, "200 OK", "404 Not Found", 1),
		open + entry(weekend) + entry("bad data") + closeTag,
		open + entry(weekend) + entry(feed()) + closeTag,
		open + entry(weekend) + "<D:response><D:status>HTTP/1.1 507 Insufficient Storage</D:status></D:response>" + closeTag,
		open + closeTag,
	} {
		_, _, err = f.parse([]byte(broken))
		require.Error(t, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = f.fetch(ctx)
	require.ErrorIs(t, err, context.Canceled)
	assert.NotContains(t, err.Error(), "/bookings/")

	cfg.caldav.URL = server.URL + "/redirect/"
	_, err = Open(cfg).fetch(t.Context())
	require.ErrorIs(t, err, errStatus)
}

func TestCalDAVRejectsCleartext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "login")
	require.NoError(t, os.WriteFile(path, []byte(`{"url":"http://example.test/booking/","username":"reader","password":"demo"}`), 0o600))
	var cfg Config
	require.Error(t, cfg.UseCalDAV(path))
}
