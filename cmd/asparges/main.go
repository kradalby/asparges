// Command asparges serves aspargesgaarden.no. Public pages go out on a local
// listener that nginx exposes to the internet; metrics, debug and the
// admin app are served only on the service's own tsnet node.
//
// Flags may also be set through ASPARGES_-prefixed environment variables
// (e.g. ASPARGES_DATA_DIR). TS_AUTHKEY enrols the tsnet node unattended.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/kradalby/kra/tsauth"
	"github.com/kradalby/kra/web"
	"github.com/peterbourgon/ff/v4"
	"github.com/peterbourgon/ff/v4/ffhelp"
	"golang.org/x/sync/errgroup"

	"github.com/kradalby/asparges/booking"
	"github.com/kradalby/asparges/db"
	"github.com/kradalby/asparges/db/dbsqlc"
	"github.com/kradalby/asparges/images"
	"github.com/kradalby/asparges/seo"
	"github.com/kradalby/asparges/server"
	"github.com/kradalby/asparges/site"
	"github.com/kradalby/asparges/static"
)

const envPrefix = "ASPARGES"

func main() { os.Exit(run()) }

func run() int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	lvl := new(slog.LevelVar)
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))
	slog.SetDefault(log)

	a := &app{log: log, lvl: lvl}
	cmd := newRootCmd(a)

	err := parse(cmd, os.Args[1:])
	if err == nil {
		err = cmd.Run(ctx)
	}

	switch {
	case err == nil:
		return 0
	case errors.Is(err, ff.ErrHelp):
		fmt.Fprintln(os.Stderr, ffhelp.Command(cmd.GetSelected()))
		return 0
	case errors.Is(err, ff.ErrNoExec):
		fmt.Fprintln(os.Stderr, ffhelp.Command(cmd.GetSelected()))
		return 2
	default:
		log.Error("asparges failed", "err", err)
		return 1
	}
}

// devOnlyFlags are for local work and the browser tests, never a deploy:
// the NixOS module does not pass them and the environment cannot set them,
// so an EnvironmentFile line cannot put the admin on the listener nginx
// exposes.
var devOnlyFlags = map[string]bool{
	"dev":          true, // no Tailscale, the admin on the local listener
	"e2e-fixtures": true, // hooks that delete everything, and a fixed day
}

var errDevFromEnv = errors.New("dev-only flags must be given on the command line")

func parse(cmd *ff.Command, args []string) error {
	for name := range devOnlyFlags {
		key := envPrefix + "_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
		if _, ok := os.LookupEnv(key); ok {
			return fmt.Errorf("%w: %s is set", errDevFromEnv, key)
		}
	}

	return cmd.Parse(args, ff.WithEnvVarPrefix(envPrefix))
}

type app struct {
	log      *slog.Logger
	lvl      *slog.LevelVar
	logLevel string
	serve    serveConfig
}

type serveConfig struct {
	dataDir     string
	listenAddr  string
	hostname    string
	baseURL     string
	authKeyPath string
	dev         bool
	noindex     bool
	umamiSiteID string
	calendarURL string
	caldavFile  string
	e2eFixtures string
}

func newRootCmd(a *app) *ff.Command {
	fs := ff.NewFlagSet("asparges")
	fs.StringVar(&a.logLevel, 0, "log-level", "info", "log level: debug, info, warn or error")

	return &ff.Command{
		Name:        "asparges",
		Usage:       "asparges <SUBCOMMAND> [FLAGS]",
		Flags:       fs,
		Subcommands: []*ff.Command{newServeCmd(a, fs)},
	}
}

func newServeCmd(a *app, parent *ff.FlagSet) *ff.Command {
	cfg := &a.serve
	fs := ff.NewFlagSet("serve").SetParent(parent)
	fs.StringVar(&cfg.dataDir, 0, "data-dir", "/var/lib/asparges", "state directory: database, photos, tsnet identity")
	fs.StringVar(&cfg.listenAddr, 0, "listen-addr", "127.0.0.1:8090", "local listener for the public site (nginx proxies to it)")
	fs.StringVar(&cfg.hostname, 0, "hostname", "asparges", "tailnet hostname of the admin node")
	fs.StringVar(&cfg.baseURL, 0, "base-url", "https://aspargesgaarden.no", "public origin used for absolute links, without a trailing slash")
	fs.StringVar(&cfg.authKeyPath, 0, "tailscale-auth-key-path", "", "file holding the Tailscale auth key (TS_AUTHKEY takes precedence)")
	fs.BoolVar(&cfg.dev, 0, "dev", "local development: no Tailscale, metrics and admin on the loopback-only local listener")
	fs.BoolVar(&cfg.noindex, 0, "noindex", "keep the site out of search engines (beta): noindex on every response, robots.txt disallows all, no IndexNow")
	fs.StringVar(&cfg.umamiSiteID, 0, "umami-site-id", "", "the site's id on the Umami server; empty puts no tracker on the pages")
	fs.StringVar(&cfg.caldavFile, 0, "caldav-file", "", "private JSON file with the booking calendar URL and read-only CalDAV credentials")
	fs.StringVar(&cfg.calendarURL, 0, "calendar-url", "", "public iCal address of the booking calendar, read every 5 minutes")
	fs.StringVar(&cfg.e2eFixtures, 0, "e2e-fixtures", "", "with --dev: the browser tests' photo folder; fills an empty data directory with their data, runs the clock from their fixed day and mounts the hooks POST /__reset (deletes everything), /__touch/{id} and /__crop/{id}")

	return &ff.Command{
		Name:      "serve",
		Usage:     "asparges serve [FLAGS]",
		ShortHelp: "serve the public site and the tailnet admin",
		Flags:     fs,
		Exec: func(ctx context.Context, _ []string) error {
			err := a.lvl.UnmarshalText([]byte(a.logLevel))
			if err != nil {
				return fmt.Errorf("invalid --log-level %q: %w", a.logLevel, err)
			}

			return serve(ctx, a.log, *cfg)
		},
	}
}

var (
	errBaseURL        = errors.New("--base-url must be an http(s) origin without path, query or trailing slash")
	errDevOnly        = errors.New("--e2e-fixtures needs --dev")
	errCalendarURL    = errors.New("--calendar-url must be an http(s) address")
	errCalendarSource = errors.New("choose only one of --calendar-url and --caldav-file")
)

func (c serveConfig) validate() error {
	u, err := url.Parse(c.baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.Path != "" || strings.ContainsAny(c.baseURL, "?#") || u.User != nil {
		return fmt.Errorf("%w: %q", errBaseURL, c.baseURL)
	}

	if c.dev {
		if err := tsauth.CheckDevListen(c.listenAddr); err != nil {
			return err
		}
	}

	if !c.dev && c.e2eFixtures != "" {
		return errDevOnly
	}

	if c.calendarURL != "" && c.caldavFile != "" {
		return errCalendarSource
	}
	if c.calendarURL != "" {
		u, err := url.Parse(c.calendarURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return fmt.Errorf("%w: %q", errCalendarURL, c.calendarURL)
		}
	}

	return nil
}

// indexNowEndpoint is where page changes are announced: nowhere from a
// laptop or from the beta site, which must stay out of search engines.
func (c serveConfig) indexNowEndpoint() string {
	if c.dev || c.noindex {
		return ""
	}

	return seo.IndexNowEndpoint
}

func serve(ctx context.Context, log *slog.Logger, cfg serveConfig) error {
	err := cfg.validate()
	if err != nil {
		return err
	}

	// Built after srv, whose tailnet the admin needs.
	var public *server.Server

	srv, err := web.NewServer(web.ServerConfig{
		Hostname:        cfg.hostname,
		LocalAddr:       cfg.listenAddr,
		AuthKey:         os.Getenv("TS_AUTHKEY"),
		AuthKeyPath:     cfg.authKeyPath,
		EnableTailscale: !cfg.dev,
	}, web.WithLogger(log),
		// tsnet defaults its state to $HOME/.config, which is /var/empty under
		// the hardened unit; keep it in the writable state directory instead.
		web.WithTailscaleStateDir(filepath.Join(cfg.dataDir, "tsnet")),
		// ListenAndServe, the only caller, starts once public is set.
		web.WithLocalMiddleware(func(h http.Handler) http.Handler { return public.LocalHeaders(h) }),
		web.WithTailnetMiddleware(func(h http.Handler) http.Handler { return public.TailnetHeaders(h) }))
	if err != nil {
		return fmt.Errorf("build server: %w", err)
	}

	d, imageKey, lock, err := openData(ctx, log, cfg.dataDir)
	if err != nil {
		return err
	}
	defer lock.Close()
	defer d.Close()

	now := time.Now

	if cfg.e2eFixtures != "" {
		now = (&e2eClock{}).now
	}

	store := site.NewStore(d, now, imageKey)

	imgs, err := images.New(cfg.dataDir, store.Catalog(), images.WithLogger(log), images.WithKey(imageKey))
	if err != nil {
		return fmt.Errorf("photo store: %w", err)
	}

	if cfg.e2eFixtures != "" {
		if err := e2eOpen(ctx, d.Queries(), store, imgs, cfg.e2eFixtures); err != nil {
			return err
		}
	}

	key, err := store.IndexNowKey(ctx)
	if err != nil {
		return err
	}

	admin := server.AdminConfig{Photos: imgs}
	if !cfg.dev {
		admin.Tailnet = srv.TailscaleLocalClient()
	}

	var cal *booking.Feed
	if cfg.calendarURL != "" || cfg.caldavFile != "" {
		feed := booking.Config{
			URL:  cfg.calendarURL,
			Path: filepath.Join(cfg.dataDir, booking.FileName),
			Now:  now,
			Log:  log,
			// Run, the only caller, starts once public is set.
			Changed: func() { public.CalendarChanged() },
		}
		if cfg.caldavFile != "" {
			if err := feed.UseCalDAV(cfg.caldavFile); err != nil {
				return err
			}
		}
		cal = booking.Open(feed)
	}

	public = server.New(server.Config{
		BaseURL:          cfg.baseURL,
		Dev:              cfg.dev,
		Store:            store,
		Images:           imgs,
		Now:              now,
		Log:              log,
		NoIndex:          cfg.noindex,
		IndexNowKey:      key,
		IndexNowEndpoint: cfg.indexNowEndpoint(),
		Admin:            admin,
		UmamiSiteID:      cfg.umamiSiteID,
		Calendar:         cal,
	})
	pub, err := public.Public()
	if err != nil {
		return err
	}

	srv.HandleLocal("/", pub)

	// In --dev, Public carries the admin on the loopback listener.
	if !cfg.dev {
		gated, err := public.Admin()
		if err != nil {
			return err
		}

		// The tsnet listener is the admin's origin: the admin and the files
		// its app loads, never a public page with a third-party script.
		srv.HandleTSOnly("/admin/", gated)
		srv.HandleTSOnly(static.Prefix, pub)
		srv.HandleTSOnly("/img/", pub)
	}

	if cfg.e2eFixtures != "" {
		hooks := e2eHooks(store, imgs, public, cfg.e2eFixtures)
		srv.Handle("POST /__reset", hooks)
		srv.Handle("POST /__touch/{id}", hooks)
		srv.Handle("POST /__crop/{id}", hooks)
	}

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error { return srv.ListenAndServe(ctx) })
	g.Go(func() error { return imgs.Run(ctx) })
	g.Go(func() error { return public.Run(ctx) })
	g.Go(func() error { return sweepUnusedPhotos(ctx, log, store, public) })

	if cal != nil {
		g.Go(func() error { return cal.Run(ctx) })
	}

	return g.Wait()
}

// unusedPhotoAge is how long a photo no event or gallery uses is kept after
// its last upload or edit, or after it was taken out of use: a form left
// unsaved over a week's break still finds its photos, and a photo removed
// by mistake can be put back.
const unusedPhotoAge = 7 * 24 * time.Hour

// sweepEvery spaces the unused-photo sweeps after the one at start.
const sweepEvery = 24 * time.Hour

// sweepUnusedPhotos deletes unused photos at start and every sweepEvery.
// Changed hands the sha256s of every deleted photo whose files are not yet
// gone to the photo store, which removes them.
func sweepUnusedPhotos(ctx context.Context, log *slog.Logger, store *site.Store, srv *server.Server) error {
	t := time.NewTicker(sweepEvery)
	defer t.Stop()

	for {
		sweepOnce(ctx, log, store, srv)

		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func sweepOnce(ctx context.Context, log *slog.Logger, store *site.Store, srv *server.Server) {
	gone, err := store.DeleteUnusedPhotos(ctx, unusedPhotoAge)

	switch {
	case err != nil && ctx.Err() == nil:
		log.ErrorContext(ctx, "delete unused photos", "err", err)
	case len(gone) > 0:
		log.InfoContext(ctx, "deleted unused photos", "count", len(gone), "sha256", gone)
	}

	// These and every deleted photo whose files a restart or a failed
	// removal left behind.
	pending, err := store.DeletedPhotos(ctx)
	if err != nil && ctx.Err() == nil {
		log.ErrorContext(ctx, "list deleted photos", "err", err)
	}

	if len(pending) > 0 {
		srv.Changed(pending...)
	}
}

// openData claims the state directory (images.Claim), reads its image key,
// then opens the database in it, creating all three. A key refused, or
// photos without this site's database, stop the start before the database
// is made or migrated; this site's database naming none of the photos, or
// recording another key, stops it after. The caller closes the claim last.
func openData(ctx context.Context, log *slog.Logger, dataDir string) (*db.DB, images.Key, io.Closer, error) {
	// The unit's StateDirectoryMode; group access is for litestream.
	if err := os.MkdirAll(dataDir, 0o770); err != nil { //nolint:gosec // see above
		return nil, "", nil, fmt.Errorf("creating %s: %w", dataDir, err)
	}

	lock, err := images.Claim(dataDir)
	if err != nil {
		return nil, "", nil, err
	}

	if err := dbBesidePhotos(ctx, dataDir); err != nil {
		_ = lock.Close()
		return nil, "", nil, err
	}

	key, err := images.LoadKey(dataDir, log)
	if err != nil {
		_ = lock.Close()
		return nil, "", nil, err
	}

	d, err := openDB(ctx, dataDir)
	if err != nil {
		_ = lock.Close()
		return nil, "", nil, err
	}

	if err := dbNamesPhotos(ctx, d, dataDir); err != nil {
		_ = d.Close()
		_ = lock.Close()

		return nil, "", nil, err
	}

	if err := keyMatchesDB(ctx, d, key, dataDir); err != nil {
		_ = d.Close()
		_ = lock.Close()

		return nil, "", nil, err
	}

	return d, key, lock, nil
}

// imageKeySetting holds the image key's fingerprint (images.Key.Fingerprint).
const imageKeySetting = "image_key_fingerprint"

// keyMatchesDB records the key's fingerprint in a database that has none,
// and refuses a key other than the one it records: that one named every
// photo's addresses, so another, from another install or made when it was
// lost, would end them all.
func keyMatchesDB(ctx context.Context, d *db.DB, key images.Key, dataDir string) error {
	q, fp := d.Queries(), key.Fingerprint()

	err := q.InsertSettingIfMissing(ctx, dbsqlc.InsertSettingIfMissingParams{Name: imageKeySetting, Value: fp})
	if err != nil {
		return fmt.Errorf("recording the image key's fingerprint: %w", err)
	}

	got, err := q.GetSetting(ctx, imageKeySetting)
	if err != nil {
		return fmt.Errorf("reading the image key's fingerprint: %w", err)
	}

	if got != fp {
		return fmt.Errorf("image key %s is not the one the site database at %s was used with: restore the key that came with the database (docs/deploy.md, Backups and restore), or, to give every photo new addresses, delete the database's record of the old key as docs/deploy.md, Releases, says: DELETE FROM settings WHERE name = '%s'",
			filepath.Join(dataDir, images.KeyFile), filepath.Join(dataDir, "asparges.db"), imageKeySetting)
	}

	return nil
}

// dbNamesPhotos refuses this site's database beside photos in originals/
// when it names none: an upload's files and a delete's stay named until
// they are placed or gone, so they came with another database.
func dbNamesPhotos(ctx context.Context, d *db.DB, dataDir string) error {
	photos, err := images.HasOriginals(dataDir)
	if err != nil {
		return fmt.Errorf("looking for photos: %w", err)
	}

	if !photos {
		return nil
	}

	owns, err := d.Queries().OwnsPhotoFiles(ctx)
	if err != nil {
		return fmt.Errorf("looking for photos in the database: %w", err)
	}

	if owns == 0 {
		return fmt.Errorf("the site database at %s names no photo, beside photos in originals/: restore the one they came with (docs/deploy.md, Backups and restore), or move originals/ aside to start an empty site", filepath.Join(dataDir, "asparges.db"))
	}

	return nil
}

// dbBesidePhotos holds one rule: with photos in originals/, the start goes
// on only with a database this site made beside them. Anything else there
// (none, an empty file, another program's) means it was lost, and a
// database made here would be what litestream replicates and restores from
// then on.
func dbBesidePhotos(ctx context.Context, dataDir string) error {
	photos, err := images.HasOriginals(dataDir)
	if err != nil {
		return fmt.Errorf("looking for photos: %w", err)
	}

	if !photos {
		return nil
	}

	path := filepath.Join(dataDir, "asparges.db")
	if err := db.Made(ctx, path); err != nil {
		return fmt.Errorf("no site database at %s beside photos in originals/ (%w): restore it (docs/deploy.md, Backups and restore), or move originals/ aside to start an empty site", path, err)
	}

	return nil
}

func openDB(ctx context.Context, dataDir string) (*db.DB, error) {
	// SQLite would create the database 0644, and gives -wal and -shm the
	// database's mode; litestream, in the group, writes all three. Chmod,
	// not the create mode alone: the caller's umask cuts that, and a seeded
	// or restored database arrives with whatever mode it had.
	path := filepath.Join(dataDir, "asparges.db")

	f, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o660) //nolint:gosec // see above
	if err != nil {
		return nil, fmt.Errorf("creating database: %w", err)
	}

	err = f.Chmod(0o660) //nolint:gosec // see above
	_ = f.Close()

	if err != nil {
		return nil, fmt.Errorf("making the database group-writable: %w", err)
	}

	d, err := db.Open(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}

	return d, nil
}
