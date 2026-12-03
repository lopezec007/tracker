package importer

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tracker/internal/store"
	"tracker/internal/testdb"
)

var ctx = context.Background()

// The schema a tracker 0.1.x SQLite file has (version 2), and what the first
// release had (version 1: no icons, colours or server id).
const (
	schemaV2 = `
CREATE TABLE entities (id TEXT PRIMARY KEY, name TEXT NOT NULL, source TEXT NOT NULL,
	icon TEXT NOT NULL DEFAULT '', color TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE fixes (id INTEGER PRIMARY KEY AUTOINCREMENT, entity_id TEXT NOT NULL REFERENCES entities(id),
	received_at TEXT NOT NULL, device_time TEXT, lat REAL NOT NULL, lon REAL NOT NULL, accuracy_m REAL, altitude_m REAL,
	speed_mps REAL, heading_deg REAL, battery_pct INTEGER, metadata TEXT);
CREATE INDEX fixes_entity_time ON fixes(entity_id, received_at, id);
PRAGMA user_version = 2;`
	schemaV1 = `
CREATE TABLE entities (id TEXT PRIMARY KEY, name TEXT NOT NULL, source TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE fixes (id INTEGER PRIMARY KEY AUTOINCREMENT, entity_id TEXT NOT NULL REFERENCES entities(id),
	received_at TEXT NOT NULL, device_time TEXT, lat REAL NOT NULL, lon REAL NOT NULL, accuracy_m REAL, altitude_m REAL,
	speed_mps REAL, heading_deg REAL, battery_pct INTEGER, metadata TEXT);
PRAGMA user_version = 1;`
	serverID = "0b6f3c5e-8d1a-4e2f-9a7b-3c4d5e6f7a8b"
)

// sqliteFile makes a SQLite file from the statements and returns its path.
// In WAL mode with keepOpen, the connection stays open until the test ends,
// as a service that was killed leaves it: what was written is in the
// write-ahead log beside the file, not in the file.
func sqliteFile(t *testing.T, keepOpen bool, stmts ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tracker.db")
	dsn := "file:" + path
	if keepOpen {
		dsn += "?_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if keepOpen {
		t.Cleanup(func() { db.Close() })
	} else if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// The data of the file most tests import.
var sample = []string{
	schemaV2,
	`INSERT INTO meta VALUES ('server_id', '` + serverID + `')`,
	`INSERT INTO entities VALUES ('phone-b', 'Bea', 'phone', 'special_star', '#ff8800', '2026-10-22T10:00:00.250000000Z', '2026-10-23T11:30:00.999000000Z')`,
	`INSERT INTO entities VALUES ('VE2ABC-9', 'VE2ABC-9', 'aprs', '', '', '2026-10-20T08:00:00.000000000Z', '2026-10-20T08:00:00.000000000Z')`,
	`INSERT INTO entities VALUES ('phone-idle', 'Idle', 'phone', '', '', '2026-10-25T08:00:00.000000000Z', '2026-10-25T08:00:00.000000000Z')`,
	// Ids with gaps (fixes were deleted), a batch that shares its receive time, every column filled once.
	`INSERT INTO fixes VALUES (3, 'phone-b', '2026-10-22T10:00:05.123456789Z', '2026-10-22T10:00:03.900000000Z', 45.123456789, -73.987654321, 4.567, -12.344, 13.8888, 359.994, 83, '{"provider":"gps","sats":11}')`,
	`INSERT INTO fixes VALUES (4, 'phone-b', '2026-10-22T10:00:05.123456789Z', NULL, 45.5, -73.6, NULL, NULL, NULL, NULL, NULL, NULL)`,
	`INSERT INTO fixes VALUES (9, 'VE2ABC-9', '2026-10-22T11:00:00.000000000Z', NULL, -33.9, 151.2, NULL, 30000, 250, 90, NULL, '{"path":"WIDE1-1"}')`,
	`INSERT INTO fixes VALUES (12, 'phone-b', '2026-10-24T09:00:00.500000000Z', '2026-10-24T09:00:00.000000000Z', 90, -180, 0, 0, 0, 360, 100, '{}')`,
	`UPDATE sqlite_sequence SET seq = 40 WHERE name = 'fixes'`,
}

func mustRun(t *testing.T, st *store.Store, path string) *Report {
	t.Helper()
	rep, err := Run(ctx, st.Pool, path)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	return rep
}

func TestImport(t *testing.T) {
	st := testdb.New(t)
	path := sqliteFile(t, false, sample...)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	made, _ := st.ServerID(ctx)

	rep := mustRun(t, st, path)
	if rep.Entities != 3 || rep.Fixes != 4 || rep.ServerID != serverID || !rep.FromFile || len(rep.Warnings) != 0 {
		t.Fatalf("report: %+v", rep)
	}
	var out bytes.Buffer
	rep.Print(&out)
	if !strings.Contains(out.String(), "3 entities and 4 fixes") || !strings.Contains(out.String(), serverID) {
		t.Errorf("printed report:\n%s", out.String())
	}

	// The file is as it was, and nothing was left beside it.
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Errorf("the SQLite file was changed (%v)", err)
	}
	if left, _ := filepath.Glob(path + "-*"); len(left) != 0 {
		t.Errorf("files left beside the SQLite file: %v", left)
	}

	// The server is still the one the phones know.
	if id, err := st.ServerID(ctx); err != nil || id != serverID || id == made {
		t.Errorf("server id: %q %v (the schema was made with %s)", id, err, made)
	}

	// The entities, by name, with what they had; times to the second.
	es, err := st.ListEntities(ctx)
	if err != nil || len(es) != 3 {
		t.Fatalf("entities: %+v %v", es, err)
	}
	bea, idle, aprs := es[0], es[1], es[2]
	if bea.ID != "phone-b" || bea.Name != "Bea" || bea.Source != "phone" || bea.Icon != "special_star" || bea.Color != "#ff8800" ||
		bea.CreatedAt != "2026-10-22T10:00:00Z" || bea.UpdatedAt != "2026-10-23T11:30:00Z" {
		t.Errorf("Bea: %+v", bea)
	}
	if aprs.ID != "VE2ABC-9" || aprs.Source != "aprs" || aprs.Icon != "" || aprs.Color != "" || aprs.Latest == nil || aprs.Latest.ID != 9 {
		t.Errorf("the APRS station: %+v", aprs)
	}
	if idle.ID != "phone-idle" || idle.Latest != nil {
		t.Errorf("the entity without fixes: %+v", idle)
	}
	if bea.Latest == nil || bea.Latest.ID != 12 {
		t.Errorf("Bea's latest: %+v", bea.Latest)
	}

	// The fixes, under their old ids, in their old order; times to the
	// second, measurements to their columns' places.
	fixes, err := st.ListFixes(ctx, "phone-b", store.FixQuery{})
	if err != nil || len(fixes) != 3 || fixes[0].ID != 3 || fixes[1].ID != 4 || fixes[2].ID != 12 {
		t.Fatalf("Bea's fixes: %+v %v", fixes, err)
	}
	f := fixes[0]
	if f.ReceivedAt != "2026-10-22T10:00:05Z" || *f.DeviceTime != "2026-10-22T10:00:03Z" ||
		f.Lat != 45.1234568 || f.Lon != -73.9876543 || *f.AccuracyM != 4.57 || *f.AltitudeM != -12.34 ||
		*f.SpeedMps != 13.89 || *f.HeadingDeg != 359.99 || *f.BatteryPct != 83 || string(f.Metadata) != `{"sats":11,"provider":"gps"}` {
		t.Errorf("the first fix: %+v (metadata %s)", f, f.Metadata)
	}
	if f := fixes[1]; f.ReceivedAt != fixes[0].ReceivedAt || f.DeviceTime != nil || f.AccuracyM != nil || f.AltitudeM != nil ||
		f.SpeedMps != nil || f.HeadingDeg != nil || f.BatteryPct != nil || f.Metadata != nil {
		t.Errorf("the fix with nothing but a position: %+v", f)
	}
	if f := fixes[2]; f.Lat != 90 || f.Lon != -180 || *f.AccuracyM != 0 || *f.HeadingDeg != 360 || *f.BatteryPct != 100 || string(f.Metadata) != `{}` {
		t.Errorf("the fix at the edges: %+v", f)
	}

	// New fixes are numbered on from the last one copied, and the entities
	// take them as before.
	_, latest, err := st.InsertFixes(ctx, "phone-b", []store.NewFix{{Lat: 1, Lon: 2}})
	if err != nil || latest.ID != 13 {
		t.Fatalf("a fix after the import: %+v %v", latest, err)
	}
	if _, err := st.UpsertEntity(ctx, "phone-new", "New", ""); err != nil {
		t.Fatalf("an entity after the import: %v", err)
	}

	// A second import is refused, and changes nothing.
	if _, err := Run(ctx, st.Pool, path); err == nil || !strings.Contains(err.Error(), "already holds") {
		t.Fatalf("importing into a schema in use: %v", err)
	}
	if es, _ := st.ListEntities(ctx); len(es) != 4 {
		t.Fatalf("entities after the refused import: %d", len(es))
	}
}

// A file whose latest writes are still in its write-ahead log (the service
// was killed, or is somehow still running) is read with them.
func TestImportReadsTheWriteAheadLog(t *testing.T) {
	st := testdb.New(t)
	path := sqliteFile(t, true, sample...)
	if info, err := os.Stat(path + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("the test's file has no write-ahead log: %v", err)
	}
	wal, _ := os.ReadFile(path + "-wal")
	if rep := mustRun(t, st, path); rep.Entities != 3 || rep.Fixes != 4 {
		t.Fatalf("report: %+v", rep)
	}
	if after, _ := os.ReadFile(path + "-wal"); !bytes.Equal(wal, after) {
		t.Error("the write-ahead log was changed")
	}

	// And BackupFile copies both.
	dir := filepath.Join(t.TempDir(), "backups")
	copied, err := BackupFile(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(filepath.Base(copied), "tracker-pre-burrow-") || !strings.HasSuffix(copied, ".db") {
		t.Errorf("the copy's name: %s", copied)
	}
	for _, suffix := range []string{"", "-wal"} {
		a, _ := os.ReadFile(path + suffix)
		b, err := os.ReadFile(copied + suffix)
		if err != nil || !bytes.Equal(a, b) {
			t.Errorf("the copy of tracker.db%s differs (%v)", suffix, err)
		}
		if info, err := os.Stat(copied + suffix); err == nil && info.Mode().Perm() != 0o600 {
			t.Errorf("the copy of tracker.db%s is readable by others: %v", suffix, info.Mode())
		}
	}
	if info, _ := os.Stat(dir); info.Mode().Perm() != 0o700 {
		t.Errorf("the backup directory's mode: %v", info.Mode())
	}
	// The copy is itself a file that imports.
	if rep := mustRun(t, testdb.New(t), copied); rep.Fixes != 4 {
		t.Fatalf("importing the copy: %+v", rep)
	}
}

// The first release's files: no icons, no colours, no server id.
func TestImportVersion1(t *testing.T) {
	st := testdb.New(t)
	made, _ := st.ServerID(ctx)
	path := sqliteFile(t, false,
		schemaV1,
		`INSERT INTO entities VALUES ('old', 'Old', 'phone', '2026-10-22T00:00:00.000000000Z', '2026-10-22T00:00:00.000000000Z')`,
		`INSERT INTO fixes (entity_id, received_at, lat, lon) VALUES ('old', '2026-10-22T00:00:01.000000000Z', 1, 2)`)
	rep := mustRun(t, st, path)
	if rep.Entities != 1 || rep.Fixes != 1 || rep.FromFile || rep.ServerID != made {
		t.Fatalf("report: %+v (the schema was made with %s)", rep, made)
	}
	e, err := st.GetEntity(ctx, "old")
	if err != nil || e.Name != "Old" || e.Icon != "" || e.Color != "" || e.Latest == nil || e.Latest.Lat != 1 {
		t.Fatalf("the entity: %+v %v", e, err)
	}
}

// What the columns cannot hold is left out and said; the fix is copied.
func TestImportLeavesOutWhatCannotBeStored(t *testing.T) {
	st := testdb.New(t)
	path := sqliteFile(t, false,
		schemaV2,
		`INSERT INTO meta VALUES ('server_id', 'not-a-uuid')`,
		`INSERT INTO entities VALUES ('p', '  ' || char(0) || 'Pat' || char(0) || ' ', 'phone', 'Not An Icon', 'red', '2026-10-22T00:00:00.000000000Z', '2026-10-22T00:00:00.000000000Z')`,
		`INSERT INTO fixes VALUES (1, 'p', '2026-10-22T00:00:01.000000000Z', 'yesterday', 1, 2, 1e9, -1e9, 1e6, 400, 250, '{"a":"x\u0000y"}')`,
		`INSERT INTO fixes VALUES (2, 'p', '2026-10-22T00:00:02.000000000Z', NULL, 3, 4, -5, NULL, -1, -1, -1, '[1,2]')`,
		`INSERT INTO fixes VALUES (3, 'p', '2026-10-22T00:00:03.000000000Z', NULL, 5, 6, 7, 8, 9, 10, 11, 'null')`)
	rep := mustRun(t, st, path)
	if rep.Entities != 1 || rep.Fixes != 3 || rep.FromFile {
		t.Fatalf("report: %+v", rep)
	}
	all := strings.Join(rep.Warnings, "\n")
	for _, want := range []string{
		"server id", `became "Pat"`, "icon", "colour",
		"1 fix had a device_time", "2 fixes had an accuracy_m", "1 fix had an altitude_m", "2 fixes had a speed_mps",
		"2 fixes had a heading_deg", "2 fixes had a battery_pct", "2 fixes had metadata",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("no warning about %q in:\n%s", want, all)
		}
	}
	e, err := st.GetEntity(ctx, "p")
	if err != nil || e.Name != "Pat" || e.Icon != "" || e.Color != "" {
		t.Fatalf("the entity: %+v %v", e, err)
	}
	fixes, err := st.ListFixes(ctx, "p", store.FixQuery{})
	if err != nil || len(fixes) != 3 {
		t.Fatalf("fixes: %+v %v", fixes, err)
	}
	for _, f := range fixes[:2] {
		if f.DeviceTime != nil || f.AccuracyM != nil || f.AltitudeM != nil || f.SpeedMps != nil || f.HeadingDeg != nil || f.BatteryPct != nil || f.Metadata != nil {
			t.Errorf("fix %d kept something it could not: %+v", f.ID, f)
		}
	}
	if f := fixes[2]; *f.AccuracyM != 7 || *f.AltitudeM != 8 || *f.SpeedMps != 9 || *f.HeadingDeg != 10 || *f.BatteryPct != 11 || f.Metadata != nil {
		t.Errorf("the fix that was fine: %+v", f)
	}
}

func TestImportRefusals(t *testing.T) {
	entity := `INSERT INTO entities VALUES ('p', 'P', 'phone', '', '', '2026-10-22T00:00:00.000000000Z', '2026-10-22T00:00:00.000000000Z')`
	notSQLite := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(notSQLite, []byte("this is not a database, however long it goes on for\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ path, want string }{
		"no such file":      {filepath.Join(t.TempDir(), "nothing.db"), "no such file"},
		"not a database":    {notSQLite, "not a"},
		"another program's": {sqliteFile(t, false, `CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT)`), "not a tracker database"},
		"a newer version":   {sqliteFile(t, false, schemaV2, `PRAGMA user_version = 3`), "schema version 3"},
		"a position off the globe": {sqliteFile(t, false, schemaV2, entity,
			`INSERT INTO fixes (entity_id, received_at, lat, lon) VALUES ('p', '2026-10-22T00:00:01.000000000Z', 91, 0)`), "not on the globe"},
		"a latitude that is no number": {sqliteFile(t, false, schemaV2, entity,
			`INSERT INTO fixes (entity_id, received_at, lat, lon) VALUES ('p', '2026-10-22T00:00:01.000000000Z', 1, 0)`,
			`INSERT INTO fixes (entity_id, received_at, lat, lon) VALUES ('p', '2026-10-22T00:00:02.000000000Z', 'north', 0)`), "the fix after fix 1"},
		"a time that is none": {sqliteFile(t, false, schemaV2, entity,
			`INSERT INTO fixes (entity_id, received_at, lat, lon) VALUES ('p', 'noon', 1, 0)`), "received_at"},
		"an id the tracker does not allow": {sqliteFile(t, false, schemaV2,
			`INSERT INTO entities VALUES ('a b', 'P', 'phone', '', '', '2026-10-22T00:00:00.000000000Z', '2026-10-22T00:00:00.000000000Z')`), "its id"},
	} {
		t.Run(name, func(t *testing.T) {
			st := testdb.New(t)
			made, _ := st.ServerID(ctx)
			if _, err := Run(ctx, st.Pool, c.path); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("import: %v (want an error with %q)", err, c.want)
			}
			// Nothing of a refused file is in: not its entities, not its server id.
			if es, _ := st.ListEntities(ctx); len(es) != 0 {
				t.Errorf("entities after a refused import: %+v", es)
			}
			if id, _ := st.ServerID(ctx); id != made {
				t.Errorf("the server id changed: %s -> %s", made, id)
			}
		})
	}
}
