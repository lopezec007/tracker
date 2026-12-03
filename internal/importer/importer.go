// Package importer copies the data of a tracker 0.1.x SQLite file into the
// tracker's PostgreSQL schema (`tracker import-sqlite`).
//
// It is run once, when an installation moves into the Burrow portal's
// database, by deploy/migrate-to-burrow.sh, as the service's own user: the
// tracker's schema is all it writes.
//
// Everything happens in one transaction: either the whole file is in, or
// the schema is as it was.
//
//   - The file itself is never opened. It is copied (with its write-ahead
//     log, if the service left one) into a temporary directory, and the copy
//     is what is read. A file of either schema version there has been (with
//     or without icons, colours and a server id) is taken as it is.
//   - Entities keep the id their phones know them by, their name, source,
//     icon and colour, and the times they were made and last changed.
//   - Every fix is copied under its old id, so that what a client remembers
//     of the history still names the same fixes, and new fixes are numbered
//     on from there.
//   - The installation keeps its server id: the phones were set up with it
//     and would refuse a tracker that gave another.
//   - A schema that already holds entities or fixes is refused.
//
// What PostgreSQL's columns cannot hold as it is, is brought into shape:
// time stamps lose their fractions of a second, and positions and the other
// measurements are rounded to the decimal places their columns have (seven
// for latitude and longitude, two for the rest). That is said once, in the
// report. What had to be left out (a measurement far outside what the column
// holds, metadata PostgreSQL cannot store) is counted in the report's
// warnings; the fix itself is always copied.
package importer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "modernc.org/sqlite"

	"tracker/internal/store"
)

// newestFileVersion is the newest schema version (PRAGMA user_version) a
// tracker SQLite file ever had: 1 is entities and fixes, 2 added icons,
// colours and the server id.
const newestFileVersion = 2

// Report is what an import did.
type Report struct {
	Entities int   // entities copied
	Fixes    int64 // fixes copied
	// ServerID is the installation's id after the import, and FromFile
	// whether it is the file's (a file from before there were server ids has
	// none, and the schema keeps the one it was made with).
	ServerID string
	FromFile bool
	// Warnings lists what could not be copied as it was.
	Warnings []string
}

// Print writes the report as the command shows it.
func (r *Report) Print(w io.Writer) {
	fmt.Fprintf(w, "Copied: %d %s and %d %s, each under the id it had.\n",
		r.Entities, plural(int64(r.Entities), "entity", "entities"), r.Fixes, plural(r.Fixes, "fix", "fixes"))
	if r.FromFile {
		fmt.Fprintf(w, "Server id: %s, as before: the phones still know this tracker.\n", r.ServerID)
	} else {
		fmt.Fprintf(w, "Server id: %s (the file had none: it is from before the tracker had one).\n", r.ServerID)
	}
	fmt.Fprintln(w, "Times are kept to the second, positions to seven decimal places of a degree (about a centimetre)")
	fmt.Fprintln(w, "and the other measurements to two: what the file had beyond that was rounded off.")
	for _, msg := range r.Warnings {
		fmt.Fprintln(w, "warning:", msg)
	}
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func (r *Report) warn(format string, a ...any) {
	r.Warnings = append(r.Warnings, fmt.Sprintf(format, a...))
}

// copyFile copies src to dst, which must not exist yet and is the owner's
// alone to read.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}

// copyDatabase copies the SQLite file at src to dst, and with it its
// write-ahead log when there is one: what the service had not yet written
// into the file itself is in there.
func copyDatabase(src, dst string) error {
	if err := copyFile(src, dst); err != nil {
		return err
	}
	if _, err := os.Stat(src + "-wal"); err == nil {
		if err := copyFile(src+"-wal", dst+"-wal"); err != nil {
			os.Remove(dst)
			return err
		}
	}
	return nil
}

// BackupFile copies the SQLite file at from into dir as
// tracker-pre-burrow-<UTC time>.db (with its write-ahead log beside it, if
// it has one) and returns the copy's path. The copies are the owner's alone
// to read, like the directory if it has to be made.
func BackupFile(from, dir string) (string, error) {
	if dir == "" {
		return "", errors.New("no backup directory is set")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create the backup directory: %w", err)
	}
	dst := filepath.Join(dir, "tracker-pre-burrow-"+time.Now().UTC().Format("20060102T150405Z")+".db")
	if err := copyDatabase(from, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// The rules the schema's CHECK constraints have, for what a file may hold
// that they would refuse.
var (
	validKey    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	validSource = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	validIcon   = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)
	validColor  = regexp.MustCompile(`^#[0-9a-f]{6}$`)
	validUUID   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// fileTime reads a time stamp as the file has it (RFC 3339, UTC, with
// fractions of a second) into the second it falls in.
func fileTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC().Truncate(time.Second), nil
}

// columns lists the columns of a table of the file ("" for a table it does
// not have).
func columns(ctx context.Context, src *sql.DB, table string) (map[string]bool, error) {
	rows, err := src.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}

// Run copies the tracker SQLite file at from into the schema the pool's
// sessions work in, which must be migrated and hold no entities or fixes.
func Run(ctx context.Context, pool *pgxpool.Pool, from string) (*Report, error) {
	// A copy, so that the file is not so much as opened: SQLite would fold
	// its write-ahead log into it and leave files of its own beside it.
	tmp, err := os.MkdirTemp("", "tracker-import-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	work := filepath.Join(tmp, "tracker.db")
	if err := copyDatabase(from, work); err != nil {
		return nil, fmt.Errorf("copy %s to read it: %w", from, err)
	}
	src, err := sql.Open("sqlite", "file:"+work+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	defer src.Close()
	src.SetMaxOpenConns(1)

	var version int
	if err := src.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return nil, fmt.Errorf("%s is not a SQLite database the tracker can read: %w", from, err)
	}
	entityCols, err := columns(ctx, src, "entities")
	if err != nil {
		return nil, fmt.Errorf("%s is not a SQLite database the tracker can read: %w", from, err)
	}
	fixCols, err := columns(ctx, src, "fixes")
	if err != nil {
		return nil, err
	}
	if !entityCols["id"] || !fixCols["entity_id"] {
		return nil, fmt.Errorf("%s is not a tracker database: it has no entities and fixes tables", from)
	}
	if version > newestFileVersion {
		return nil, fmt.Errorf("%s has schema version %d, and the newest a tracker SQLite file ever had is %d: it was not written by a tracker this one knows", from, version, newestFileVersion)
	}
	metaCols, err := columns(ctx, src, "meta")
	if err != nil {
		return nil, err
	}

	rep := &Report{}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// Nothing else writes while this runs (the service is stopped for
		// the move; this makes sure).
		if _, err := tx.Exec(ctx, `LOCK TABLE Entities, Fixes, Settings IN EXCLUSIVE MODE`); err != nil {
			return err
		}
		var entities, fixes int64
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM Entities), (SELECT count(*) FROM Fixes)`).Scan(&entities, &fixes); err != nil {
			return err
		}
		if entities > 0 || fixes > 0 {
			return fmt.Errorf("the schema already holds %d %s and %d %s: a file is imported into an empty one only",
				entities, plural(entities, "entity", "entities"), fixes, plural(fixes, "fix", "fixes"))
		}

		rowOf, err := copyEntities(ctx, src, tx, entityCols, rep)
		if err != nil {
			return err
		}
		if err := copyFixes(ctx, src, tx, rowOf, rep); err != nil {
			return err
		}
		// New fixes are numbered on from the last one copied.
		if rep.Fixes > 0 {
			if _, err := tx.Exec(ctx, `SELECT setval(pg_get_serial_sequence(format('%I.fixes', current_schema()), 'id'), (SELECT max(ID) FROM Fixes))`); err != nil {
				return err
			}
		}

		if metaCols["key"] {
			var id string
			err := src.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'server_id'`).Scan(&id)
			switch {
			case errors.Is(err, sql.ErrNoRows):
			case err != nil:
				return err
			case !validUUID.MatchString(id):
				rep.warn("the file's server id (%q) is not a UUID and was not carried over; phones pinned to it will ask to be set up again", id)
			default:
				if _, err := tx.Exec(ctx, `UPDATE Settings SET Value = $1 WHERE Name = 'server_id'`, id); err != nil {
					return err
				}
				rep.FromFile = true
			}
		}
		if err := tx.QueryRow(ctx, `SELECT Value FROM Settings WHERE Name = 'server_id'`).Scan(&rep.ServerID); err != nil {
			return fmt.Errorf("read the server id: %w", err)
		}

		// What arrived is what was read.
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM Entities), (SELECT count(*) FROM Fixes)`).Scan(&entities, &fixes); err != nil {
			return err
		}
		if entities != int64(rep.Entities) || fixes != rep.Fixes {
			return fmt.Errorf("the schema holds %d entities and %d fixes after copying %d and %d", entities, fixes, rep.Entities, rep.Fixes)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rep, nil
}

// copyEntities copies the file's entities and returns, for each one's id in
// the file, the number of its row in the schema.
func copyEntities(ctx context.Context, src *sql.DB, tx pgx.Tx, cols map[string]bool, rep *Report) (map[string]int32, error) {
	icon, color := `''`, `''`
	if cols["icon"] {
		icon = "icon"
	}
	if cols["color"] {
		color = "color"
	}
	// In the order they were made, so that the rows' numbers follow it.
	rows, err := src.QueryContext(ctx, `SELECT id, name, source, `+icon+`, `+color+`, created_at, updated_at FROM entities ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rowOf := map[string]int32{}
	for rows.Next() {
		var key, name, source, icon, color, createdAt, updatedAt string
		if err := rows.Scan(&key, &name, &source, &icon, &color, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		if !validKey.MatchString(key) {
			return nil, fmt.Errorf("entity %q: its id is not one the tracker allows (1 to 64 of A-Z, a-z, 0-9, '.', '_', '-')", key)
		}
		if !validSource.MatchString(source) {
			return nil, fmt.Errorf("entity %s: its source %q is not one the tracker allows", key, source)
		}
		created, err := fileTime(createdAt)
		if err != nil {
			return nil, fmt.Errorf("entity %s: created_at: %w", key, err)
		}
		updated, err := fileTime(updatedAt)
		if err != nil {
			return nil, fmt.Errorf("entity %s: updated_at: %w", key, err)
		}
		clean := strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(name, ""), "\x00", ""))
		if utf8.RuneCountInString(clean) > store.MaxName {
			clean = strings.TrimSpace(string([]rune(clean)[:store.MaxName]))
		}
		if clean == "" {
			clean = key
		}
		if clean != name {
			rep.warn("entity %s: its name %q cannot be stored as it is and became %q", key, name, clean)
		}
		if icon != "" && !validIcon.MatchString(icon) {
			rep.warn("entity %s: its icon %q is not an icon name and was left out", key, icon)
			icon = ""
		}
		if c := strings.ToLower(color); color != "" && !validColor.MatchString(c) {
			rep.warn("entity %s: its colour %q is not \"#rrggbb\" and was left out", key, color)
			color = ""
		} else {
			color = c
		}
		var row int32
		if err := tx.QueryRow(ctx, `INSERT INTO Entities (Key, Name, Source, Icon, Color, Created_UTC, Updated_UTC)
			VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''), $6::timestamp, $7::timestamp) RETURNING ID`,
			key, clean, source, icon, color, created, updated).Scan(&row); err != nil {
			return nil, fmt.Errorf("entity %s: %w", key, err)
		}
		rowOf[key] = row
		rep.Entities++
	}
	return rowOf, rows.Err()
}

// leftOut counts, by what it was, what the fixes had that could not be
// kept.
type leftOut struct {
	deviceTime, accuracy, altitude, speed, heading, battery, metadata int64
}

func (l leftOut) report(rep *Report) {
	for _, c := range []struct {
		n    int64
		what string
	}{
		{l.deviceTime, "a device_time that is not a time"},
		{l.accuracy, fmt.Sprintf("an accuracy_m outside 0 to %d", store.MaxMeters)},
		{l.altitude, fmt.Sprintf("an altitude_m beyond %d either way", store.MaxMeters)},
		{l.speed, fmt.Sprintf("a speed_mps outside 0 to %d", store.MaxMPS)},
		{l.heading, "a heading_deg outside 0 to 360"},
		{l.battery, "a battery_pct outside 0 to 100"},
		{l.metadata, "metadata that is not a JSON object PostgreSQL can hold"},
	} {
		if c.n > 0 {
			rep.warn("%d %s had %s: copied without it", c.n, plural(c.n, "fix", "fixes"), c.what)
		}
	}
}

// measure is a measurement of the file as its column takes it: nil for none,
// and for one outside lo..hi, which is counted.
func measure(v sql.NullFloat64, lo, hi float64, count *int64) any {
	if !v.Valid {
		return nil
	}
	if math.IsNaN(v.Float64) || v.Float64 < lo || v.Float64 > hi {
		*count++
		return nil
	}
	return v.Float64
}

// copyFixes copies the file's fixes, in the order of their ids, straight
// into the table (COPY): a tracker that has run for a while has millions.
func copyFixes(ctx context.Context, src *sql.DB, tx pgx.Tx, rowOf map[string]int32, rep *Report) error {
	rows, err := src.QueryContext(ctx, `SELECT id, entity_id, received_at, device_time, lat, lon,
		accuracy_m, altitude_m, speed_mps, heading_deg, battery_pct, metadata FROM fixes ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var out leftOut
	var last int64 // the id of the fix read before this one
	n, err := tx.CopyFrom(ctx, pgx.Identifier{"fixes"},
		[]string{"id", "entity_id", "received_utc", "device_utc", "latitude", "longitude",
			"accuracy_meters", "altitude_meters", "speed_mps", "heading_degrees", "battery_percent", "metadata"},
		pgx.CopyFromFunc(func() ([]any, error) {
			if !rows.Next() {
				return nil, rows.Err()
			}
			var id int64
			var entity, receivedAt string
			var deviceTime, metadata sql.NullString
			var lat, lon float64
			var accuracy, altitude, speed, heading sql.NullFloat64
			var battery sql.NullInt64
			if err := rows.Scan(&id, &entity, &receivedAt, &deviceTime, &lat, &lon,
				&accuracy, &altitude, &speed, &heading, &battery, &metadata); err != nil {
				// A column holding what the tracker never wrote there (text
				// for a number, say): SQLite allows it, the file was edited.
				return nil, fmt.Errorf("the fix after fix %d holds something that is not what its column is for: %w", last, err)
			}
			last = id
			row, ok := rowOf[entity]
			if !ok {
				return nil, fmt.Errorf("fix %d belongs to entity %q, which the file does not have", id, entity)
			}
			received, err := fileTime(receivedAt)
			if err != nil {
				return nil, fmt.Errorf("fix %d: received_at: %w", id, err)
			}
			if math.IsNaN(lat) || lat < -90 || lat > 90 || math.IsNaN(lon) || lon < -180 || lon > 180 {
				return nil, fmt.Errorf("fix %d: its position (%v, %v) is not on the globe", id, lat, lon)
			}
			var device any
			if deviceTime.Valid {
				if t, err := fileTime(deviceTime.String); err == nil {
					device = t
				} else {
					out.deviceTime++
				}
			}
			var pct any
			if battery.Valid {
				if battery.Int64 >= 0 && battery.Int64 <= 100 {
					pct = int16(battery.Int64)
				} else {
					out.battery++
				}
			}
			var meta any
			if metadata.Valid {
				if m, err := store.CleanMetadata(json.RawMessage(metadata.String)); err != nil {
					out.metadata++
				} else if m != nil {
					meta = *m
				}
			}
			return []any{id, row, received, device, lat, lon,
				measure(accuracy, 0, store.MaxMeters, &out.accuracy),
				measure(altitude, -store.MaxMeters, store.MaxMeters, &out.altitude),
				measure(speed, 0, store.MaxMPS, &out.speed),
				measure(heading, 0, 360, &out.heading),
				pct, meta}, nil
		}))
	if err != nil {
		return fmt.Errorf("copy the fixes: %w", err)
	}
	rep.Fixes = n
	out.report(rep)
	return nil
}
