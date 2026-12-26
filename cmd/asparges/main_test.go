package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/peterbourgon/ff/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kradalby/kra/tsauth"

	"github.com/kradalby/asparges/db"
	"github.com/kradalby/asparges/db/dbsqlc"
	"github.com/kradalby/asparges/images"
	"github.com/kradalby/asparges/seo"
	"github.com/kradalby/asparges/server"
	"github.com/kradalby/asparges/site"
	"github.com/kradalby/asparges/ui"
)

func TestServeFlags(t *testing.T) {
	defaults := serveConfig{
		dataDir:    "/var/lib/asparges",
		listenAddr: "127.0.0.1:8090",
		hostname:   "asparges",
		baseURL:    "https://aspargesgaarden.no",
	}

	tests := []struct {
		name string
		args []string
		env  map[string]string
		want func(c *serveConfig)
	}{
		{
			name: "defaults",
			args: []string{"serve"},
			want: func(*serveConfig) {},
		},
		{
			name: "flags",
			args: []string{
				"serve", "--dev", "--data-dir=/tmp/a", "--listen-addr=localhost:1",
				"--hostname=beta", "--base-url=https://beta.aspargesgaarden.no",
				"--tailscale-auth-key-path=/run/key",
			},
			want: func(c *serveConfig) {
				c.dev = true
				c.dataDir = "/tmp/a"
				c.listenAddr = "localhost:1"
				c.hostname = "beta"
				c.baseURL = "https://beta.aspargesgaarden.no"
				c.authKeyPath = "/run/key"
			},
		},
		{
			name: "env",
			args: []string{"serve"},
			env: map[string]string{
				"ASPARGES_DATA_DIR":    "/srv/asparges",
				"ASPARGES_LISTEN_ADDR": "127.0.0.1:2",
			},
			want: func(c *serveConfig) {
				c.dataDir = "/srv/asparges"
				c.listenAddr = "127.0.0.1:2"
			},
		},
		{
			name: "flag-beats-env",
			args: []string{"serve", "--hostname=flag"},
			env:  map[string]string{"ASPARGES_HOSTNAME": "env"},
			want: func(c *serveConfig) { c.hostname = "flag" },
		},
		{
			name: "noindex",
			args: []string{"serve"},
			env:  map[string]string{"ASPARGES_NOINDEX": "true"},
			want: func(c *serveConfig) { c.noindex = true },
		},
		{
			name: "umami",
			args: []string{"serve"},
			env:  map[string]string{"ASPARGES_UMAMI_SITE_ID": "11111111-2222-4333-8444-555555555555"},
			want: func(c *serveConfig) { c.umamiSiteID = "11111111-2222-4333-8444-555555555555" },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			a := &app{}
			cmd := newRootCmd(a)
			require.NoError(t, parse(cmd, tt.args))
			require.Equal(t, "serve", cmd.GetSelected().Name)

			want := defaults
			tt.want(&want)

			if diff := cmp.Diff(want, a.serve, cmp.AllowUnexported(serveConfig{})); diff != "" {
				t.Errorf("serveConfig mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// startServe runs serve in --dev on a free loopback port until the test ends
// and returns its address once it answers.
func startServe(t *testing.T, cfg serveConfig) string {
	t.Helper()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())

	base := "http://" + addr
	cfg.dataDir, cfg.listenAddr, cfg.baseURL, cfg.dev = t.TempDir(), addr, base, true

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- serve(ctx, slog.New(slog.DiscardHandler), cfg) }()

	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/", nil)
		require.NoError(c, err)

		res, err := http.DefaultClient.Do(req)
		require.NoError(c, err)
		_ = res.Body.Close()
	}, 30*time.Second, 50*time.Millisecond)

	return base
}

// The router answers an unclean path itself, before the site's handler:
// that answer carries the listener's headers too, and the admin's in --dev.
func TestServeHeadersOnEveryResponse(t *testing.T) {
	base := startServe(t, serveConfig{noindex: true})
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	for _, tt := range []struct {
		path string
		code int
		csp  string
	}{
		{"/lokaler//", http.StatusTemporaryRedirect, ui.CSP(ui.Umami{})},
		{"/finnes-ikke", http.StatusNotFound, ui.CSP(ui.Umami{})},
		{"/admin//", http.StatusTemporaryRedirect, ui.AdminCSP()},
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+tt.path, nil)
		require.NoError(t, err)

		res, err := client.Do(req)
		require.NoError(t, err)
		require.NoError(t, res.Body.Close())

		require.Equal(t, tt.code, res.StatusCode, tt.path)
		require.Equal(t, []string{tt.csp}, res.Header.Values("Content-Security-Policy"), tt.path)
		require.Equal(t, []string{"nosniff"}, res.Header.Values("X-Content-Type-Options"), tt.path)
		require.Equal(t, []string{"noindex"}, res.Header.Values("X-Robots-Tag"), tt.path)
	}
}

// Search engines hear of changes only from the real site.
func TestIndexNowEndpoint(t *testing.T) {
	require.Equal(t, seo.IndexNowEndpoint, serveConfig{}.indexNowEndpoint())
	require.Empty(t, serveConfig{dev: true}.indexNowEndpoint())
	require.Empty(t, serveConfig{noindex: true}.indexNowEndpoint())
}

func TestServeConfigValidate(t *testing.T) {
	tests := []struct {
		name     string
		baseURL  string
		listen   string
		dev      bool
		calendar string
		caldav   string
		wantErr  error
	}{
		{name: "prod", baseURL: "https://aspargesgaarden.no", listen: "127.0.0.1:8090"},
		{name: "prod-any-addr", baseURL: "https://aspargesgaarden.no", listen: ":8090"},
		{name: "dev-ipv4", dev: true, baseURL: "http://localhost:8090", listen: "127.0.0.1:8090"},
		{name: "dev-ipv6", dev: true, baseURL: "http://localhost:8090", listen: "[::1]:8090"},
		{name: "dev-localhost", dev: true, baseURL: "http://localhost:8090", listen: "localhost:8090"},
		// Dev metrics must never reach a non-loopback interface.
		{name: "dev-all", dev: true, baseURL: "http://localhost:8090", listen: ":8090", wantErr: tsauth.ErrDevNotLoopback},
		{name: "dev-public", dev: true, baseURL: "http://localhost:8090", listen: "0.0.0.0:8090", wantErr: tsauth.ErrDevNotLoopback},
		{name: "dev-lan", dev: true, baseURL: "http://localhost:8090", listen: "192.168.1.2:8090", wantErr: tsauth.ErrDevNotLoopback},
		{name: "dev-garbage", dev: true, baseURL: "http://localhost:8090", listen: "nope", wantErr: tsauth.ErrDevNotLoopback},
		{name: "base-trailing-slash", baseURL: "https://aspargesgaarden.no/", listen: "127.0.0.1:8090", wantErr: errBaseURL},
		{name: "base-path", baseURL: "https://aspargesgaarden.no/x", listen: "127.0.0.1:8090", wantErr: errBaseURL},
		{name: "base-no-scheme", baseURL: "aspargesgaarden.no", listen: "127.0.0.1:8090", wantErr: errBaseURL},
		{name: "base-ftp", baseURL: "ftp://aspargesgaarden.no", listen: "127.0.0.1:8090", wantErr: errBaseURL},
		{name: "base-query", baseURL: "https://aspargesgaarden.no?x=1", listen: "127.0.0.1:8090", wantErr: errBaseURL},
		{name: "base-empty-query", baseURL: "https://aspargesgaarden.no?", listen: "127.0.0.1:8090", wantErr: errBaseURL},
		{name: "base-empty-fragment", baseURL: "https://aspargesgaarden.no#", listen: "127.0.0.1:8090", wantErr: errBaseURL},
		{name: "base-port-only", baseURL: "http://:8090", listen: "127.0.0.1:8090", wantErr: errBaseURL},
		{name: "calendar", baseURL: "https://aspargesgaarden.no", listen: "127.0.0.1:8090", calendar: "https://calendar.example/a%40b/basic.ics"},
		{name: "two calendars", baseURL: "https://aspargesgaarden.no", listen: ":8090", calendar: "https://calendar.example/feed", caldav: "/run/calendar", wantErr: errCalendarSource},
		{name: "calendar-port-only", baseURL: "https://aspargesgaarden.no", listen: "127.0.0.1:8090", calendar: "https://:443/basic.ics", wantErr: errCalendarURL},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := serveConfig{baseURL: tt.baseURL, listenAddr: tt.listen, dev: tt.dev, calendarURL: tt.calendar, caldavFile: tt.caldav}.validate()
			require.ErrorIs(t, err, tt.wantErr)
		})
	}
}

// Every setting the server takes is settable through services.asparges
// (owner rule): each serve flag, the root ones included, must be rendered
// into the unit by nix/module.nix, and the dev-only ones never.
func TestEveryServeFlagIsInTheModule(t *testing.T) {
	module, err := os.ReadFile(filepath.Join("..", "..", "nix", "module.nix"))
	require.NoError(t, err)

	var serve *ff.Command
	for _, c := range newRootCmd(&app{}).Subcommands {
		if c.Name == "serve" {
			serve = c
		}
	}
	require.NotNil(t, serve)

	// Only the unit's command line counts, and not its comments.
	start := strings.Index(string(module), "ExecStart = ")
	require.NotEqual(t, -1, start, "no ExecStart in nix/module.nix")
	end := strings.Index(string(module)[start:], ");\n")
	require.NotEqual(t, -1, end, "ExecStart in nix/module.nix does not end in );")

	var execStart strings.Builder
	for line := range strings.Lines(string(module)[start : start+end]) {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			execStart.WriteString(line)
		}
	}

	require.NoError(t, serve.Flags.WalkFlags(func(f ff.Flag) error {
		name, _ := f.GetLongName()
		rendered := strings.Contains(execStart.String(), `"--`+name+`=`) || strings.Contains(execStart.String(), `"--`+name+`"`)

		if devOnlyFlags[name] {
			assert.NotContains(t, string(module), `"--`+name, "--%s is dev-only: the module must not pass it", name)
		} else {
			assert.True(t, rendered, "--%s has no services.asparges option rendered into the unit in nix/module.nix", name)
		}

		return nil
	}))

	// The module puts the root flags after "serve"; they must parse there.
	a := &app{}
	require.NoError(t, newRootCmd(a).Parse([]string{"serve", "--log-level=debug", "--data-dir=/var/lib/x"}))
	require.Equal(t, "debug", a.logLevel)
}

func TestDevOnlyFlagsNotFromEnv(t *testing.T) {
	for _, key := range []string{"ASPARGES_DEV", "ASPARGES_E2E_FIXTURES"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "true")
			require.ErrorIs(t, parse(newRootCmd(&app{}), []string{"serve"}), errDevFromEnv)
		})
	}

	a := &app{}
	require.NoError(t, parse(newRootCmd(a), []string{"serve", "--dev"}))
	require.True(t, a.serve.dev)
}

// The browser tests' hooks delete everything: never on a real deploy.
func TestServeE2EOnlyInDev(t *testing.T) {
	c := serveConfig{baseURL: "https://aspargesgaarden.no", listenAddr: "127.0.0.1:8090", e2eFixtures: "/tmp/fixtures"}
	require.ErrorIs(t, c.validate(), errDevOnly)

	c.dev = true
	require.NoError(t, c.validate())
}

// A photo taken out of the gallery survives the daily sweep for
// unusedPhotoAge from that moment, then goes, files and all.
func TestSweepUnusedPhotos(t *testing.T) {
	dir := t.TempDir()

	d, err := db.Open(t.Context(), filepath.Join(dir, "asparges.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.Close() })

	clock := &e2eClock{}
	store := site.NewStore(d, clock.now, "")

	imgs, err := images.New(dir, store.Catalog())
	require.NoError(t, err)

	srv := server.New(server.Config{BaseURL: "http://127.0.0.1:8090", Dev: true, Store: store, Images: imgs, Now: clock.now})
	log := slog.New(slog.DiscardHandler)

	f, err := os.Open(filepath.Join("..", "..", "images", "testdata", "upright.jpg"))
	require.NoError(t, err)
	defer f.Close()

	var p site.Photo

	o, err := imgs.Intake(t.Context(), f, func(o images.Original) (err error) {
		p, _, err = store.AddPhoto(t.Context(), site.Photo{SHA256: o.SHA256, MIME: o.MIME, Width: o.Width, Height: o.Height})
		return err
	})
	require.NoError(t, err)
	require.NoError(t, store.SetGallery(t.Context(), []int64{p.ID}, nil))
	srv.Changed(p.SHA256) // as the upload does

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- imgs.Run(ctx) }()

	variants := filepath.Join(dir, "variants", fmt.Sprintf("v%d", images.PipelineVersion), o.SHA256[:2], o.SHA256)

	require.Eventually(t, func() bool { return imgs.Status(p.Image()).State == images.StateReady },
		time.Minute, 20*time.Millisecond)
	require.DirExists(t, variants)

	// Long in the gallery, then taken out: the grace runs from now.
	clock.advance(30 * 24 * time.Hour)
	require.NoError(t, store.SetGallery(t.Context(), nil, []int64{p.ID}))

	clock.advance(unusedPhotoAge - time.Hour)
	sweepOnce(t.Context(), log, store, srv)

	_, err = store.Photo(t.Context(), p.ID)
	require.NoError(t, err, "inside the grace period")

	clock.advance(2 * time.Hour)
	sweepOnce(t.Context(), log, store, srv)

	_, err = store.Photo(t.Context(), p.ID)
	require.ErrorIs(t, err, site.ErrNotFound)

	orig := filepath.Join(dir, "originals", o.SHA256[:2], o.SHA256+".jpg")
	require.Eventually(t, func() bool {
		_, err := os.Stat(orig)
		return errors.Is(err, fs.ErrNotExist)
	}, time.Minute, 20*time.Millisecond, "the photo store removes its files")
	require.NoDirExists(t, variants)

	cancel()
	require.NoError(t, <-done)
}

// sweepWorld is a serve's image side over one data folder: the photo store
// with its worker running, and the server whose Changed feeds it. stop is a
// restart's first half; a new world over the same folder is its second.
type sweepWorld struct {
	store *site.Store
	imgs  *images.Store
	srv   *server.Server
	stop  func()
}

func newSweepWorld(t *testing.T, dir string, store *site.Store, now func() time.Time) *sweepWorld {
	t.Helper()

	imgs, err := images.New(dir, store.Catalog())
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- imgs.Run(ctx) }()

	w := &sweepWorld{
		store: store,
		imgs:  imgs,
		srv:   server.New(server.Config{BaseURL: "http://127.0.0.1:8090", Dev: true, Store: store, Images: imgs, Now: now}),
	}

	var stopped bool

	w.stop = func() {
		if stopped {
			return
		}

		stopped = true

		cancel()
		require.NoError(t, <-done)
	}
	t.Cleanup(w.stop)

	return w
}

// upload stores testdata/name as the admin does.
func (w *sweepWorld) upload(t *testing.T, name string) site.Photo {
	t.Helper()

	f, err := os.Open(filepath.Join("..", "..", "images", "testdata", name))
	require.NoError(t, err)
	defer f.Close()

	var p site.Photo

	_, err = w.imgs.Intake(t.Context(), f, func(o images.Original) (err error) {
		p, _, err = w.store.AddPhoto(t.Context(), site.Photo{SHA256: o.SHA256, MIME: o.MIME, Width: o.Width, Height: o.Height})

		return err
	})
	require.NoError(t, err)
	w.srv.Changed(p.SHA256)

	return p
}

// ready waits for the worker to have built p, and so to have done
// everything asked of it before.
func (w *sweepWorld) ready(t *testing.T, p site.Photo) {
	t.Helper()

	require.Eventually(t, func() bool {
		return w.imgs.Status(p.Image()).State == images.StateReady
	}, time.Minute, 20*time.Millisecond)
}

func pending(t *testing.T, store *site.Store) []string {
	t.Helper()

	shas, err := store.DeletedPhotos(t.Context())
	require.NoError(t, err)

	return shas
}

// A deleted photo's files go even when the worker never heard of the
// delete, a restart having come first: only the delete's own record leads
// the sweep at start to them. They stay while an upload of the same bytes
// writes its row, and once that row is back.
func TestSweepFinishesDeletesCutShort(t *testing.T) {
	for _, tt := range []struct {
		name string
		// after the restart, before the sweep
		then func(t *testing.T, w *sweepWorld) site.Photo
		gone bool
	}{
		{name: "deleted, restarted", gone: true},
		{
			name: "deleted, restarted, uploaded again",
			then: func(t *testing.T, w *sweepWorld) site.Photo {
				t.Helper()
				return w.upload(t, "upright.jpg")
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()

			d, err := db.Open(t.Context(), filepath.Join(dir, "asparges.db"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = d.Close() })

			clock := &e2eClock{}
			store := site.NewStore(d, clock.now, "")

			w := newSweepWorld(t, dir, store, clock.now)
			p := w.upload(t, "upright.jpg")
			w.ready(t, p)

			_, err = store.RemovePhoto(t.Context(), p.ID) // and no Changed: the restart came first
			require.NoError(t, err)
			require.Equal(t, []string{p.SHA256}, pending(t, store))
			w.stop()

			w = newSweepWorld(t, dir, store, clock.now)
			if tt.then != nil {
				p = tt.then(t, w)
			}

			sweepOnce(t.Context(), slog.New(slog.DiscardHandler), store, w.srv)

			orig := filepath.Join(dir, "originals", p.SHA256[:2], p.SHA256+".jpg")
			if tt.gone {
				require.Eventually(t, func() bool {
					_, err := os.Stat(orig)
					return errors.Is(err, fs.ErrNotExist) && len(pending(t, store)) == 0
				}, time.Minute, 20*time.Millisecond, "the files go, and with them the record")

				return
			}

			w.ready(t, w.upload(t, "p3.jpg")) // the worker is past everything before it
			require.FileExists(t, orig)
			require.Empty(t, pending(t, store))
		})
	}

	// A crash between storing an upload's files and writing its row: the
	// record written before the files leads the next start to them.
	t.Run("stored, crashed before its row", func(t *testing.T) {
		dir := t.TempDir()

		d, err := db.Open(t.Context(), filepath.Join(dir, "asparges.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = d.Close() })

		clock := &e2eClock{}
		store := site.NewStore(d, clock.now, "")

		// No worker: the failed row write's own cleanup never runs.
		imgs, err := images.New(dir, store.Catalog())
		require.NoError(t, err)

		f, err := os.Open(filepath.Join("..", "..", "images", "testdata", "upright.jpg"))
		require.NoError(t, err)
		defer f.Close()

		crash := errors.New("crash")

		var o images.Original

		_, err = imgs.Intake(t.Context(), f, func(stored images.Original) error {
			o = stored
			return crash
		})
		require.ErrorIs(t, err, crash)

		orig := filepath.Join(dir, "originals", o.SHA256[:2], o.SHA256+".jpg")
		require.FileExists(t, orig)
		require.Equal(t, []string{o.SHA256}, pending(t, store))

		w := newSweepWorld(t, dir, store, clock.now)
		sweepOnce(t.Context(), slog.New(slog.DiscardHandler), store, w.srv)

		require.Eventually(t, func() bool {
			_, err := os.Stat(orig)
			return errors.Is(err, fs.ErrNotExist) && len(pending(t, store)) == 0
		}, time.Minute, 20*time.Millisecond, "the files go, and with them the record")
	})

	// The sweep runs while an upload of the deleted bytes waits to write its
	// row: the worker leaves the files to it, and its row ends the record.
	t.Run("deleted, restarted, swept while uploaded again", func(t *testing.T) {
		dir := t.TempDir()

		d, err := db.Open(t.Context(), filepath.Join(dir, "asparges.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = d.Close() })

		clock := &e2eClock{}
		store := site.NewStore(d, clock.now, "")

		w := newSweepWorld(t, dir, store, clock.now)
		p := w.upload(t, "upright.jpg")
		w.ready(t, p)
		_, err = store.RemovePhoto(t.Context(), p.ID)
		require.NoError(t, err)
		w.stop()

		w = newSweepWorld(t, dir, store, clock.now)

		f, err := os.Open(filepath.Join("..", "..", "images", "testdata", "upright.jpg"))
		require.NoError(t, err)
		defer f.Close()

		writing, release := make(chan struct{}), make(chan struct{})
		uploaded := make(chan error, 1)

		go func() {
			_, err := w.imgs.Intake(t.Context(), f, func(o images.Original) error {
				close(writing)
				<-release

				_, _, err := store.AddPhoto(t.Context(), site.Photo{SHA256: o.SHA256, MIME: o.MIME, Width: o.Width, Height: o.Height})

				return err
			})
			uploaded <- err
		}()

		<-writing
		sweepOnce(t.Context(), slog.New(slog.DiscardHandler), store, w.srv)
		w.ready(t, w.upload(t, "p3.jpg"))

		orig := filepath.Join(dir, "originals", p.SHA256[:2], p.SHA256+".jpg")
		require.FileExists(t, orig, "the upload holds its files")
		require.Equal(t, []string{p.SHA256}, pending(t, store), "nothing owns them yet")

		close(release)
		require.NoError(t, <-uploaded)
		w.srv.Changed(p.SHA256)
		w.ready(t, p)
		require.FileExists(t, orig)
		require.Empty(t, pending(t, store), "the row owns them")
	})
}

// siteDB makes this site's database at path, naming the photo the tests
// put in originals/.
func siteDB(t *testing.T, path string) {
	t.Helper()

	d, err := db.Open(t.Context(), path)
	require.NoError(t, err)
	_, err = d.Queries().CreatePhoto(t.Context(), dbsqlc.CreatePhotoParams{
		Sha256: strings.Repeat("ab", 32), Mime: "image/jpeg", Width: 1, Height: 1,
	})
	require.NoError(t, err)
	require.NoError(t, d.Close())
}

// Under the unit's UMask=0007 litestream, in the group, can write the
// database and the -wal and -shm SQLite makes beside it.
// Whatever the umask, and whatever mode a seeded or restored database
// arrived with, the database and its -wal and -shm are left 0660.
func TestOpenDataGroupWritable(t *testing.T) {
	for _, tt := range []struct {
		name  string
		umask int
		seed  bool // a database already there, 0644
	}{
		{name: "unit umask", umask: 0o007},
		{name: "shell umask", umask: 0o022},
		{name: "seeded 0644", umask: 0o022, seed: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			old := syscall.Umask(tt.umask)
			t.Cleanup(func() { syscall.Umask(old) })

			dir := t.TempDir()

			if tt.seed {
				siteDB(t, filepath.Join(dir, "asparges.db"))

				for _, name := range []string{"asparges.db-wal", "asparges.db-shm"} {
					require.NoError(t, os.RemoveAll(filepath.Join(dir, name)))
				}

				require.NoError(t, os.Chmod(filepath.Join(dir, "asparges.db"), 0o644))

				// With a photo beside it, the start first checks the database.
				orig := filepath.Join(dir, "originals", "ab", strings.Repeat("ab", 32)+".jpg")
				require.NoError(t, os.MkdirAll(filepath.Dir(orig), 0o750))
				require.NoError(t, os.WriteFile(orig, []byte("x"), 0o600))
			}

			d, _, lock, err := openData(t.Context(), slog.New(slog.DiscardHandler), dir)
			require.NoError(t, err)
			t.Cleanup(func() { _ = d.Close(); _ = lock.Close() })

			for _, name := range []string{"asparges.db", "asparges.db-wal", "asparges.db-shm"} {
				fi, err := os.Stat(filepath.Join(dir, name))
				require.NoError(t, err)
				assert.Equal(t, os.FileMode(0o660), fi.Mode().Perm(), name)
			}
		})
	}
}

// A second start beside a running one stops before it opens
// (and would migrate) the database.
func TestOpenDataRefusesASecondProcess(t *testing.T) {
	dir := t.TempDir()

	lock, err := images.Claim(dir)
	require.NoError(t, err)

	log := slog.New(slog.DiscardHandler)
	_, _, _, err = openData(t.Context(), log, dir) //nolint:dogsled // a refusal returns nothing else
	require.ErrorIs(t, err, images.ErrInUse)
	require.NoFileExists(t, filepath.Join(dir, "asparges.db"))

	require.NoError(t, lock.Close())

	d, _, lock, err := openData(t.Context(), log, dir)
	require.NoError(t, err)
	require.NoError(t, d.Close())
	require.NoError(t, lock.Close())
}

// Photos beside anything but this site's database are a lost database, not
// a first start: nothing is made or migrated for litestream to replicate,
// and no key. An empty file is what `sqlite3` leaves on a missing path.
func TestOpenDataRefusesPhotosWithoutADatabase(t *testing.T) {
	for _, tt := range []struct {
		name string
		make func(t *testing.T, path string)
	}{
		{name: "missing", make: func(*testing.T, string) {}},
		{name: "empty file", make: func(t *testing.T, path string) {
			t.Helper()
			require.NoError(t, os.WriteFile(path, nil, 0o600))
		}},
		{name: "dangling symlink", make: func(t *testing.T, path string) {
			t.Helper()
			require.NoError(t, os.Symlink(path+".gone", path))
		}},
		{name: "another program's database", make: func(t *testing.T, path string) {
			t.Helper()
			d, err := sql.Open("sqlite", path)
			require.NoError(t, err)
			_, err = d.ExecContext(t.Context(), "CREATE TABLE dashboard (x)")
			require.NoError(t, err)
			require.NoError(t, d.Close())
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			orig := filepath.Join(dir, "originals", "ab", strings.Repeat("ab", 32)+".jpg")
			require.NoError(t, os.MkdirAll(filepath.Dir(orig), 0o750))
			require.NoError(t, os.WriteFile(orig, []byte("x"), 0o600))

			path := filepath.Join(dir, "asparges.db")
			tt.make(t, path)
			before, _ := os.ReadFile(path)

			_, _, _, err := openData(t.Context(), slog.New(slog.DiscardHandler), dir) //nolint:dogsled // a refusal returns nothing else
			require.ErrorContains(t, err, "beside photos")
			require.NoFileExists(t, filepath.Join(dir, images.KeyFile))

			after, _ := os.ReadFile(path)
			assert.Equal(t, before, after, "the database left as it was")
			require.NoFileExists(t, path+".gone")
		})
	}

	t.Run("this site's database", func(t *testing.T) {
		dir := t.TempDir()
		orig := filepath.Join(dir, "originals", "ab", strings.Repeat("ab", 32)+".jpg")
		require.NoError(t, os.MkdirAll(filepath.Dir(orig), 0o750))
		require.NoError(t, os.WriteFile(orig, []byte("x"), 0o600))

		siteDB(t, filepath.Join(dir, "asparges.db"))

		d, _, lock, err := openData(t.Context(), slog.New(slog.DiscardHandler), dir)
		require.NoError(t, err)
		require.NoError(t, d.Close())
		require.NoError(t, lock.Close())
	})

	// Every upload and every delete leaves its photo named until its files
	// are placed or gone: none named, they came with another database.
	t.Run("this site's database, naming no photo", func(t *testing.T) {
		dir := t.TempDir()
		orig := filepath.Join(dir, "originals", "ab", strings.Repeat("ab", 32)+".jpg")
		require.NoError(t, os.MkdirAll(filepath.Dir(orig), 0o750))
		require.NoError(t, os.WriteFile(orig, []byte("x"), 0o600))

		path := filepath.Join(dir, "asparges.db")
		d, err := db.Open(t.Context(), path)
		require.NoError(t, err)
		require.NoError(t, d.Close())

		_, _, _, err = openData(t.Context(), slog.New(slog.DiscardHandler), dir) //nolint:dogsled // a refusal returns nothing else
		require.ErrorContains(t, err, "names no photo")

		// Every photo deleted, its files not removed yet: a restart goes on.
		siteDB(t, path)
		d, err = db.Open(t.Context(), path)
		require.NoError(t, err)
		q := d.Queries()
		id, err := q.GetPhotoIDBySha256(t.Context(), strings.Repeat("ab", 32))
		require.NoError(t, err)
		_, err = q.DeletePhoto(t.Context(), id)
		require.NoError(t, err)
		require.NoError(t, d.Close())

		d, _, lock, err := openData(t.Context(), slog.New(slog.DiscardHandler), dir)
		require.NoError(t, err)
		require.NoError(t, d.Close())
		require.NoError(t, lock.Close())
	})

	// A copy taken mid-write holds a hot journal, which only a writable
	// open rolls back.
	t.Run("this site's database, a write cut short", func(t *testing.T) {
		ctx := t.Context()
		src := filepath.Join(t.TempDir(), "asparges.db")
		siteDB(t, src)

		w, err := sql.Open("sqlite", src)
		require.NoError(t, err)
		t.Cleanup(func() { _ = w.Close() })
		conn, err := w.Conn(ctx)
		require.NoError(t, err)
		// Closing w alone would leave this connection, and its write, open;
		// cleanups run last first, so it is back in w's pool when w closes.
		t.Cleanup(func() { _ = conn.Close() })
		// A small cache spills the write to the file before its commit.
		_, err = conn.ExecContext(ctx, "PRAGMA journal_mode=DELETE; PRAGMA cache_size=1")
		require.NoError(t, err)
		_, err = conn.ExecContext(ctx, "BEGIN; CREATE TABLE cut (x); INSERT INTO cut VALUES (randomblob(1 << 20))")
		require.NoError(t, err)

		dir := t.TempDir()
		orig := filepath.Join(dir, "originals", "ab", strings.Repeat("ab", 32)+".jpg")
		require.NoError(t, os.MkdirAll(filepath.Dir(orig), 0o750))
		require.NoError(t, os.WriteFile(orig, []byte("x"), 0o600))

		for _, name := range []string{"asparges.db", "asparges.db-journal"} {
			b, err := os.ReadFile(filepath.Join(filepath.Dir(src), name))
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), b, 0o600))
		}

		d, _, lock, err := openData(ctx, slog.New(slog.DiscardHandler), dir)
		require.NoError(t, err)
		require.NoError(t, d.Close())
		require.NoError(t, lock.Close())
	})

	// An empty originals/ is no photo: a first start goes on.
	t.Run("empty originals", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "originals", "ab"), 0o750))

		d, _, lock, err := openData(t.Context(), slog.New(slog.DiscardHandler), dir)
		require.NoError(t, err)
		require.NoError(t, d.Close())
		require.NoError(t, lock.Close())
	})
}

// A key refused stops the start before it opens the database, so an
// upgrade that would migrate it leaves it for the release before.
func TestOpenDataRefusesABadKeyFirst(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, images.KeyFile), []byte("short\n"), 0o600))

	_, _, _, err := openData(t.Context(), slog.New(slog.DiscardHandler), dir) //nolint:dogsled // a refusal returns nothing else
	require.ErrorContains(t, err, "damaged")
	require.NoFileExists(t, filepath.Join(dir, "asparges.db"))

	// The claim is let go: the next start, with the key put back, runs.
	require.NoError(t, os.Remove(filepath.Join(dir, images.KeyFile)))

	d, key, lock, err := openData(t.Context(), slog.New(slog.DiscardHandler), dir)
	require.NoError(t, err)
	require.NotEmpty(t, key)
	require.NoError(t, d.Close())
	require.NoError(t, lock.Close())
}

// Another valid key, or a new one made when the key and the built sizes
// were both lost, would give every photo new addresses: the database's
// fingerprint of its key stops that start. A database from before the
// fingerprint, as an old backup restored, takes the key beside it.
func TestOpenDataRefusesAnotherKey(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	dir := t.TempDir()
	keyFile := filepath.Join(dir, images.KeyFile)

	start := func() (images.Key, error) {
		t.Helper()

		d, key, lock, err := openData(t.Context(), log, dir)
		if err == nil {
			require.NoError(t, d.Close())
			require.NoError(t, lock.Close())
		}

		return key, err
	}

	first, err := start()
	require.NoError(t, err)
	own, err := os.ReadFile(keyFile)
	require.NoError(t, err)

	other := t.TempDir()
	_, err = images.LoadKey(other, log)
	require.NoError(t, err)
	b, err := os.ReadFile(filepath.Join(other, images.KeyFile))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(keyFile, b, 0o600))

	_, err = start()
	require.ErrorContains(t, err, "is not the one")
	require.ErrorContains(t, err, "DELETE FROM settings WHERE name = 'image_key_fingerprint'")

	require.NoError(t, os.Remove(keyFile))
	_, err = start()
	require.ErrorContains(t, err, "is not the one")

	// The key put back.
	require.NoError(t, os.WriteFile(keyFile, own, 0o600))
	key, err := start()
	require.NoError(t, err)
	require.Equal(t, first, key)

	forget := func() {
		t.Helper()

		d, err := sql.Open("sqlite", filepath.Join(dir, "asparges.db"))
		require.NoError(t, err)
		_, err = d.ExecContext(t.Context(), "DELETE FROM settings WHERE name = 'image_key_fingerprint'")
		require.NoError(t, err)
		require.NoError(t, d.Close())
	}

	// A database from before the fingerprint: recorded at its first start.
	forget()
	_, err = start()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(keyFile, b, 0o600))
	_, err = start()
	require.ErrorContains(t, err, "is not the one")

	// The documented re-key: the record deleted, the new key taken.
	forget()
	key, err = start()
	require.NoError(t, err)
	require.NotEqual(t, first, key)
	_, err = start()
	require.NoError(t, err)
}
