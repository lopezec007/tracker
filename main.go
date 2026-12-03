// Command tracker serves the location tracker: the API the phones report to
// and read from, and the web UI.
//
// Usage:
//
//	tracker [-addr :8081|off] [-web-addr unix:/run/tracker/tracker.sock]
//	        [-db postgres:///burrow?host=/var/run/postgresql] [-schema tracker] [-backup-dir DIR]
//	        [-tile-url URL] [-static DIR] [-dev-user NAME]
//	tracker -version
//	tracker migrate [-db URL] [-schema tracker] [-backup-dir DIR]
//	tracker import-sqlite -from FILE [-db URL] [-schema tracker] [-backup-dir DIR]
//
// The flags default to the environment variables TRACKER_ADDR,
// TRACKER_WEB_ADDR, TRACKER_DATABASE_URL, TRACKER_SCHEMA,
// TRACKER_BACKUP_DIR, TRACKER_TILE_URL, TRACKER_STATIC_DIR and
// TRACKER_DEV_USER.
//
// There are two listeners over the one database:
//
//   - -web-addr is behind the Burrow portal (github.com/lopezec007/burrow),
//     which does the HTTPS and the logging in and passes each request on
//     over a unix socket, saying whom it is from; the tracker serves plain
//     HTTP on that socket (-web-addr unix:...), which only the portal can
//     reach. It is the web UI's (the map, the history and deleting it), and
//     since 0.3 the phones' too: the Android app, signed in through the
//     Burrow app on the phone, reports and reads here as its user, under
//     the portal's /tracker/. Its pages and API are written relative, so
//     they are the same there as at the root of a port of their own.
//     Without -web-addr there is neither.
//   - -addr is the port the phones had before that, and may still have:
//     plain HTTP and JSON on the private network, with no login. It can
//     read and add, never delete, and serves no pages. "off" closes it
//     (TRACKER_ADDR=off), once every phone comes in through the portal.
//
// Without a portal, for development and the end-to-end tests, -web-addr
// takes a TCP address and -dev-user the name of a user every request is then
// taken to be from (make run). On a TCP address without -dev-user the
// portal's headers are still believed, from anyone who can reach the port:
// the log says so.
//
// The data is in a schema of its own (-schema) of the database the tracker
// shares with the portal, whose Core schema has the users. On start the
// schema is brought up to date from the migrations embedded in the binary
// (internal/db/migrations). A schema that already holds data is first dumped
// with pg_dump into the backup directory (-backup-dir, TRACKER_BACKUP_DIR;
// default $STATE_DIRECTORY/backups under systemd, else ./backups); if the
// dump fails the schema is left alone and the service does not start.
//
// The two subcommands are the installer's. `tracker migrate` does what a
// start does to the schema, and exits. `tracker import-sqlite` copies the
// data of a tracker 0.1.x SQLite file into the migrated, still empty schema,
// once, when an installation moves into the portal's database
// (internal/importer has the rules).
package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lopezec007/burrow/app"
	"github.com/lopezec007/burrow/core"
	"github.com/lopezec007/burrow/ui"
	"github.com/lopezec007/burrow/web"

	"tracker/internal/api"
	"tracker/internal/db"
	"tracker/internal/importer"
	"tracker/internal/store"
)

//go:embed static
var staticFS embed.FS

// Version is the semantic version of this release and VersionDate the day it
// was cut. build is the git description, set via -ldflags "-X main.build=...".
const (
	Version     = "0.3.0"
	VersionDate = "2026-12-03"
)

var build = "dev"

// noAddr is -addr's value for no port of the phones' own.
const noAddr = "off"

// The map's tiles unless -tile-url says otherwise: OpenStreetMap's own tile
// server, which has tiles down to zoom 19.
const (
	defaultTileURL = "https://tile.openstreetmap.org/{z}/{x}/{y}.png"
	tileMaxZoom    = 19
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// checkTileURL refuses a tile template the map could not use: it must be an
// http(s) address with the {z}, {x} and {y} of a tile in it.
func checkTileURL(u string) error {
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return fmt.Errorf("%q does not start with https:// or http://", u)
	}
	for _, part := range []string{"{z}", "{x}", "{y}"} {
		if !strings.Contains(u, part) {
			return fmt.Errorf("%q has no %s", u, part)
		}
	}
	return nil
}

// defaultBackupDir is where backups go when nothing says otherwise: under
// the state directory systemd gives the service (/var/lib/tracker), else
// ./backups.
func defaultBackupDir() string {
	if dir, _, _ := strings.Cut(os.Getenv("STATE_DIRECTORY"), ":"); dir != "" {
		return filepath.Join(dir, "backups")
	}
	return "backups"
}

// schemaRE is what a schema name may be: it goes into the search path as it is.
var schemaRE = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// dbFlags are the flags the service and both subcommands share.
type dbFlags struct {
	dsn, schema, backupDir *string
}

func addDBFlags(fs *flag.FlagSet, backupUse string) dbFlags {
	return dbFlags{
		dsn:       fs.String("db", envOr("TRACKER_DATABASE_URL", "postgres:///burrow?host=/var/run/postgresql"), "PostgreSQL connection URL"),
		schema:    fs.String("schema", envOr("TRACKER_SCHEMA", "tracker"), "the schema holding the tracker's tables (the portal's users are in schema core)"),
		backupDir: fs.String("backup-dir", envOr("TRACKER_BACKUP_DIR", defaultBackupDir()), backupUse),
	}
}

// open checks the schema's name and connects.
func (f dbFlags) open(ctx context.Context) *pgxpool.Pool {
	if !schemaRE.MatchString(*f.schema) {
		log.Fatalf("-schema (TRACKER_SCHEMA) %q is not a schema name (lower-case letters, digits and _)", *f.schema)
	}
	pool, err := db.Open(ctx, *f.dsn, db.SearchPath(*f.schema))
	if err != nil {
		log.Fatalf("connect to database: %v", err)
	}
	return pool
}

// migrate brings the schema up to date. A schema already in use is dumped to
// a file before it is changed; without the dump there is no migration.
func (f dbFlags) migrate(ctx context.Context, pool *pgxpool.Pool) ([]string, error) {
	return db.MigrateWith(ctx, pool, func(ctx context.Context, current, target int) error {
		if *f.backupDir == "off" {
			log.Printf("migrating the schema from version %d to %d WITHOUT a backup (the backup directory is \"off\")", current, target)
			return nil
		}
		log.Printf("schema version %d is behind this build's %d: backing the schema up before migrating", current, target)
		path, err := db.Backup(ctx, *f.dsn, *f.backupDir, *f.schema, current)
		if err != nil {
			return fmt.Errorf("backup before migration failed, so nothing was changed: %w (fix this, or set TRACKER_BACKUP_DIR=off to migrate without a backup)", err)
		}
		log.Printf("schema %s backed up to %s (restore with pg_restore; see README)", *f.schema, path)
		return nil
	})
}

const schemaBackupUse = `where the schema is dumped before a migration ("off" = migrate without a backup)`

// devUser finds the Core user every request to the web UI is to be taken as
// (-dev-user). A name that is no one's is an error that lists who there is.
func devUser(ctx context.Context, pool *pgxpool.Pool, name string) (core.User, error) {
	u, err := core.UserByName(ctx, pool, name)
	if !errors.Is(err, core.ErrNoUser) {
		return u, err
	}
	users, err := core.Users(ctx, pool)
	if err != nil {
		return core.User{}, err
	}
	if len(users) == 0 {
		return core.User{}, fmt.Errorf("there is no user %q: the Core schema has no users yet (make demo loads some)", name)
	}
	names := make([]string, len(users))
	for i, u := range users {
		names[i] = u.Name
	}
	return core.User{}, fmt.Errorf("there is no user %q; the users are: %s", name, strings.Join(names, ", "))
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "migrate":
			migrateCmd(os.Args[2:])
			return
		case "import-sqlite":
			importCmd(os.Args[2:])
			return
		}
	}
	serve()
}

// migrateCmd is `tracker migrate`: what a start does to the schema, alone.
func migrateCmd(args []string) {
	fs := flag.NewFlagSet("tracker migrate", flag.ExitOnError)
	f := addDBFlags(fs, schemaBackupUse)
	fs.Parse(args)
	if fs.NArg() > 0 {
		log.Fatalf("tracker migrate takes flags only, not %q", fs.Arg(0))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool := f.open(ctx)
	defer pool.Close()
	applied, err := f.migrate(ctx, pool)
	if err != nil {
		log.Fatalf("migrate database: %v", err)
	}
	for _, name := range applied {
		log.Printf("applied schema migration %s", name)
	}
	if len(applied) == 0 {
		log.Printf("schema %s is up to date", *f.schema)
	}
}

// importCmd is `tracker import-sqlite`.
func importCmd(args []string) {
	fs := flag.NewFlagSet("tracker import-sqlite", flag.ExitOnError)
	f := addDBFlags(fs, `where the SQLite file is copied before the import ("off" = no copy)`)
	from := fs.String("from", "", "the tracker 0.1.x SQLite file (tracker.db); it is read, never changed")
	fs.Parse(args)
	if *from == "" || fs.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "usage: tracker import-sqlite -from FILE [-db URL] [-schema tracker] [-backup-dir DIR]")
		os.Exit(2)
	}
	log.SetFlags(0)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool := f.open(ctx)
	defer pool.Close()
	if _, err := os.Stat(*from); err != nil {
		log.Fatalf("import-sqlite: %v", err)
	}
	if *f.backupDir != "off" {
		copied, err := importer.BackupFile(*from, *f.backupDir)
		if err != nil {
			log.Fatalf("import-sqlite: copying %s into the backup directory failed, so nothing was imported: %v (fix this, or pass -backup-dir off)", *from, err)
		}
		fmt.Printf("Copied %s to %s.\n", *from, copied)
	}
	rep, err := importer.Run(ctx, pool, *from)
	if err != nil {
		log.Fatalf("import-sqlite: %v\nNothing was imported.", err)
	}
	fmt.Printf("Imported %s into schema %s.\n", *from, *f.schema)
	rep.Print(os.Stdout)
}

func serve() {
	f := addDBFlags(flag.CommandLine, schemaBackupUse)
	addr := flag.String("addr", envOr("TRACKER_ADDR", ":8081"), `listen address of the phones' own port (host:port: plain HTTP, no login), or "off" for none: the phones then come in through the portal alone`)
	webAddr := flag.String("web-addr", envOr("TRACKER_WEB_ADDR", ""), `listen address of the web UI: "unix:PATH" for the socket the Burrow portal reaches it on, or "host:port" (development); empty for no web UI`)
	tileURL := flag.String("tile-url", envOr("TRACKER_TILE_URL", defaultTileURL), "the map's tile template ({z}/{x}/{y}); OpenStreetMap's tile server by default")
	staticDir := flag.String("static", envOr("TRACKER_STATIC_DIR", ""), "serve the web UI from this directory instead of the copy built into the binary (for development)")
	devName := flag.String("dev-user", envOr("TRACKER_DEV_USER", ""), "take every request to the web UI to be from this user (a name in the Core schema) instead of asking the portal's headers: development and tests only")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("tracker %s (%s, build %s)\n", Version, VersionDate, build)
		return
	}
	if flag.NArg() > 0 {
		log.Fatalf("unknown command %q (the commands are migrate and import-sqlite; without one the tracker serves)", flag.Arg(0))
	}
	if err := checkTileURL(*tileURL); err != nil {
		log.Fatalf("-tile-url (TRACKER_TILE_URL): %v", err)
	}
	if *devName != "" && *webAddr == "" {
		log.Fatal("-dev-user (TRACKER_DEV_USER) is the web UI's: it needs -web-addr (TRACKER_WEB_ADDR)")
	}
	if *addr == noAddr && *webAddr == "" {
		log.Fatal("-addr off (TRACKER_ADDR=off) without -web-addr (TRACKER_WEB_ADDR) leaves nothing to listen on")
	}
	// Until 0.2 the data was a SQLite file, named by TRACKER_DB. A
	// configuration that still names one is not an error (the file is not
	// opened), but whoever reads the log should not think it is in use.
	if old := os.Getenv("TRACKER_DB"); old != "" {
		log.Printf("note: TRACKER_DB=%s is set and is not used: since 0.2 the data is in PostgreSQL (TRACKER_DATABASE_URL, schema %s). deploy/migrate-to-burrow.sh moves a SQLite file's data over.", old, *f.schema)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool := f.open(ctx)
	defer pool.Close()
	applied, err := f.migrate(ctx, pool)
	if err != nil {
		log.Fatalf("migrate database: %v", err)
	}
	for _, name := range applied {
		log.Printf("applied schema migration %s", name)
	}

	var dev core.User
	if *devName != "" {
		if dev, err = devUser(ctx, pool, *devName); err != nil {
			log.Fatalf("-dev-user (TRACKER_DEV_USER): %v", err)
		}
	}

	srv, err := api.New(ctx, store.New(pool), Version, VersionDate, build)
	if err != nil {
		log.Fatal(err)
	}
	done := make(chan error, 2)
	listening := 0

	// The phones' own port, where it is still open: no login, so no deleting.
	if *addr == noAddr {
		log.Printf("tracker %s (%s): the phones' own port is closed (-addr off); they come in through the portal (schema %s)", Version, build, *f.schema)
	} else {
		mux := http.NewServeMux()
		mux.Handle("/api/", srv.Handler())
		mux.Handle("/", http.NotFoundHandler())
		ln, err := app.Listen(*addr)
		if err != nil {
			log.Fatal(err)
		}
		if app.IsUnix(ln) {
			log.Fatalf("-addr (TRACKER_ADDR) %s is a unix socket: the phones' own port is a port; the socket is the portal's (-web-addr)", *addr)
		}
		log.Printf("tracker %s (%s) listening on %s (schema %s): the phones' own port, with no login; TRACKER_ADDR=off closes it", Version, build, ln.Addr(), *f.schema)
		listening++
		go func() { done <- app.Serve(ctx, ln, logRequests("", mux)) }()
	}

	// Behind the portal: the web UI (the tracker's own files with the front
	// end it shares with the portal and the other apps under _ui/) and the
	// API, with deleting in it, for whoever the portal says is asking: a
	// person at a browser, or a phone signed in through the Burrow app.
	if *webAddr != "" {
		var static fs.FS
		if *staticDir != "" {
			static = os.DirFS(*staticDir)
			log.Printf("serving the web UI from %s", *staticDir)
		} else if static, err = fs.Sub(staticFS, "static"); err != nil {
			log.Fatal(err)
		}
		static = web.Mount(static, map[string]fs.FS{"_ui": ui.FS})

		guard := app.Guard{DevUser: dev.ID}
		webMux := http.NewServeMux()
		webMux.Handle("/api/", guard.Wrap(web.Gzip(srv.WebHandler(api.Web{TileURL: *tileURL, TileMaxZoom: tileMaxZoom}))))
		webMux.Handle("/", web.Static(static, *staticDir != ""))

		wln, err := app.Listen(*webAddr)
		if err != nil {
			log.Fatal(err)
		}
		switch {
		case dev.ID != 0:
			log.Printf("WARNING: -dev-user: every request to the web UI is taken to be from %s, with no login at all (development and tests only)", dev.Name)
		case !app.IsUnix(wln):
			log.Printf("WARNING: the web UI is on a TCP address (%s) without -dev-user: whoever can reach it can say they are anyone and delete everything. In production it listens on a unix socket behind the Burrow portal.", wln.Addr())
		}
		log.Printf("listening for the portal on %s: the web UI, and the phones signed in through Burrow", wln.Addr())
		listening++
		go func() { done <- app.Serve(ctx, wln, app.SecurityHeaders(logRequests("web ", webMux))) }()
	}

	// Either listener ending ends the program: a failure at once, a signal
	// once both have finished what they were answering.
	for ; listening > 0; listening-- {
		if err := <-done; err != nil {
			log.Fatal(err)
		}
		stop()
	}
}

// logRequests writes one journal line per request: which listener (tag),
// method, path, status, duration and client address. On the web UI's
// listener, static files that were served are left out (a page load is
// dozens of them), and so is the version when it was answered: the portal
// asks for it over the socket whenever it draws its launcher.
func logRequests(tag string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		h.ServeHTTP(sw, r)
		if tag != "" && sw.status < 400 && (!strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api/version") {
			return
		}
		from := r.RemoteAddr
		if fwd := r.Header.Get("X-Forwarded-For"); tag != "" && fwd != "" {
			from = fwd // the portal's word on who it passed the request on for
		}
		log.Printf("%s%s %s %d %s %s", tag, r.Method, r.URL.RequestURI(), sw.status,
			time.Since(start).Round(time.Millisecond), from)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the writer underneath.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
