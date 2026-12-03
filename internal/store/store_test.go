package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	burrow "github.com/lopezec007/burrow/testdb"

	"tracker/internal/db"
)

var ctx = context.Background()

// openTest returns a store over a fresh, migrated schema (with the portal's
// Core beside it), dropped when the test ends. It skips the test when
// TRACKER_TEST_DATABASE_URL is not set. (internal/testdb does the same for
// other packages; it imports this one, so it cannot be used here.)
func openTest(t *testing.T) *Store {
	t.Helper()
	pool := burrow.New(t, burrow.Options{EnvVar: "TRACKER_TEST_DATABASE_URL", App: "tracker"})
	if _, err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return New(pool)
}

// exec runs a statement beside the store: what a test arranges that the
// store has no way to (a receive time in the past).
func exec(t *testing.T, s *Store, sql string, args ...any) {
	t.Helper()
	if _, err := s.Pool.Exec(ctx, sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// base is the receive time of the first batch history makes; the next ones
// follow a minute apart. (Receive times are the server's clock to the
// second, so batches made one after the other would share one.)
var base = time.Date(2026, 10, 22, 18, 0, 0, 0, time.UTC)

// batch inserts fixes as one batch and moves its receive time to at.
func batch(t *testing.T, s *Store, id string, at time.Time, fixes ...NewFix) *Fix {
	t.Helper()
	latest := mustInsert(t, s, id, fixes...)
	exec(t, s, `UPDATE Fixes SET Received_UTC = $1::timestamp WHERE ID > $2::bigint - $3::int AND ID <= $2::bigint`, at, latest.ID, len(fixes))
	latest.ReceivedAt = stamp(at)
	return latest
}

func str(s string) *string   { return &s }
func f64(f float64) *float64 { return &f }
func in(i int) *int          { return &i }

func mustEntity(t *testing.T, s *Store, id, name, source string) *Entity {
	t.Helper()
	e, err := s.UpsertEntity(ctx, id, name, source)
	if err != nil {
		t.Fatalf("upsert %s: %v", id, err)
	}
	return e
}

func mustInsert(t *testing.T, s *Store, id string, fixes ...NewFix) *Fix {
	t.Helper()
	n, latest, err := s.InsertFixes(ctx, id, fixes)
	if err != nil {
		t.Fatalf("insert into %s: %v", id, err)
	}
	if n != len(fixes) {
		t.Fatalf("accepted %d of %d", n, len(fixes))
	}
	return latest
}

func isValidation(err error) bool {
	var ve *ValidationError
	return errors.As(err, &ve)
}

func TestUpsertEntity(t *testing.T) {
	s := openTest(t)
	e := mustEntity(t, s, "phone-1", "  Evan ", "")
	if e.Name != "Evan" || e.Source != SourcePhone || e.Latest != nil || e.CreatedAt != e.UpdatedAt {
		t.Fatalf("created: %+v", e)
	}
	if _, err := time.Parse(time.RFC3339Nano, e.CreatedAt); err != nil {
		t.Fatalf("created_at not RFC 3339: %q", e.CreatedAt)
	}
	// Same name again: idempotent, updated_at unchanged.
	same := mustEntity(t, s, "phone-1", "Evan", "phone")
	if same.UpdatedAt != e.UpdatedAt {
		t.Fatalf("updated_at changed on a no-op PUT: %s -> %s", e.UpdatedAt, same.UpdatedAt)
	}
	// (Times are whole seconds: put the entity a minute into the past, so
	// that a change now shows.)
	exec(t, s, `UPDATE Entities SET Created_UTC = Created_UTC - interval '1 minute', Updated_UTC = Updated_UTC - interval '1 minute'`)
	e, _ = s.GetEntity(ctx, "phone-1")
	// Rename: same entity, updated_at moves, created_at does not.
	re := mustEntity(t, s, "phone-1", "Evan L", "")
	if re.Name != "Evan L" || re.CreatedAt != e.CreatedAt || re.UpdatedAt == e.UpdatedAt || re.Source != SourcePhone {
		t.Fatalf("renamed: %+v (was %+v)", re, e)
	}
	// Source cannot change.
	if _, err := s.UpsertEntity(ctx, "phone-1", "Evan", "aprs"); !isValidation(err) {
		t.Fatalf("source change: %v", err)
	}
	// Other sources are fine for new entities.
	a := mustEntity(t, s, "VE2ABC-9", "VE2ABC-9", "aprs")
	if a.Source != "aprs" {
		t.Fatalf("aprs entity: %+v", a)
	}
	es, err := s.ListEntities(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 2 || es[0].ID != "phone-1" || es[1].ID != "VE2ABC-9" {
		t.Fatalf("list order by name: %+v", es)
	}
	if _, err := s.GetEntity(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing entity: %v", err)
	}
}

func TestUpsertEntityValidation(t *testing.T) {
	s := openTest(t)
	cases := []struct {
		name              string
		id, ename, source string
	}{
		{"empty id", "", "x", ""},
		{"id with slash", "a/b", "x", ""},
		{"id with space", "a b", "x", ""},
		{"id too long", strings.Repeat("a", 65), "x", ""},
		{"empty name", "ok", "", ""},
		{"blank name", "ok", "   ", ""},
		{"name too long", "ok", strings.Repeat("n", 65), ""},
		{"source uppercase", "ok", "x", "Phone"},
		{"source with dot", "ok", "x", "ads.b"},
		{"source too long", "ok", "x", strings.Repeat("s", 33)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := s.UpsertEntity(ctx, c.id, c.ename, c.source); !isValidation(err) {
				t.Fatalf("expected validation error, got %v", err)
			}
		})
	}
	// Boundaries that are allowed.
	mustEntity(t, s, strings.Repeat("a", 64)+"", strings.Repeat("n", 64), strings.Repeat("s", 32))
	mustEntity(t, s, "a.b_c-D9", "x", "ads-b_2")
}

func TestInsertFixesAndLatest(t *testing.T) {
	s := openTest(t)
	mustEntity(t, s, "p", "P", "")
	meta := json.RawMessage(`{ "provider" : "gps" }`)
	latest := mustInsert(t, s, "p",
		NewFix{Lat: 45.5, Lon: -73.6, DeviceTime: str("2026-10-22T14:00:00-04:00"), AccuracyM: f64(12.5), BatteryPct: in(83), Metadata: meta},
		NewFix{Lat: 45.6, Lon: -73.7, Metadata: json.RawMessage("null")},
	)
	// Both fixes share one received_at; the later id wins.
	if latest == nil || latest.Lat != 45.6 || latest.ID != 2 || latest.EntityID != "p" {
		t.Fatalf("latest: %+v", latest)
	}
	if latest.DeviceTime != nil || latest.Metadata != nil || latest.AccuracyM != nil || latest.BatteryPct != nil {
		t.Fatalf("nullable fields should be nil: %+v", latest)
	}
	fixes, err := s.ListFixes(ctx, "p", FixQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(fixes) != 2 || fixes[0].ID != 1 || fixes[1].ID != 2 || fixes[0].ReceivedAt != fixes[1].ReceivedAt {
		t.Fatalf("fixes: %+v", fixes)
	}
	first := fixes[0]
	if first.DeviceTime == nil || *first.DeviceTime != "2026-10-22T18:00:00Z" {
		t.Fatalf("device_time should be normalised to UTC: %v", first.DeviceTime)
	}
	if string(first.Metadata) != `{"provider":"gps"}` || *first.AccuracyM != 12.5 || *first.BatteryPct != 83 {
		t.Fatalf("first: %+v", first)
	}
	if _, err := time.Parse(time.RFC3339Nano, first.ReceivedAt); err != nil {
		t.Fatalf("received_at not RFC 3339: %q", first.ReceivedAt)
	}
	// A later batch becomes the latest, and the entity carries it.
	exec(t, s, `UPDATE Fixes SET Received_UTC = Received_UTC - interval '1 minute'`)
	l2 := mustInsert(t, s, "p", NewFix{Lat: 1, Lon: 2})
	e, err := s.GetEntity(ctx, "p")
	if err != nil {
		t.Fatal(err)
	}
	if e.Latest == nil || e.Latest.ID != l2.ID || e.Latest.ID != 3 {
		t.Fatalf("entity latest: %+v", e.Latest)
	}
	es, _ := s.ListEntities(ctx)
	if len(es) != 1 || es[0].Latest == nil || es[0].Latest.ID != 3 {
		t.Fatalf("list latest: %+v", es)
	}
	// Unknown entity.
	if _, _, err := s.InsertFixes(ctx, "ghost", []NewFix{{Lat: 1, Lon: 1}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown entity: %v", err)
	}
	if _, err := s.ListFixes(ctx, "ghost", FixQuery{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown entity list: %v", err)
	}
}

func TestInsertFixesValidationIsAllOrNothing(t *testing.T) {
	s := openTest(t)
	mustEntity(t, s, "p", "P", "")
	good := NewFix{Lat: 0, Lon: 0}
	cases := []struct {
		name string
		bad  NewFix
	}{
		{"lat high", NewFix{Lat: 90.1, Lon: 0}},
		{"lat low", NewFix{Lat: -90.1, Lon: 0}},
		{"lon high", NewFix{Lat: 0, Lon: 180.1}},
		{"lon low", NewFix{Lat: 0, Lon: -180.1}},
		{"accuracy negative", NewFix{Lat: 0, Lon: 0, AccuracyM: f64(-1)}},
		{"speed negative", NewFix{Lat: 0, Lon: 0, SpeedMps: f64(-0.1)}},
		{"heading high", NewFix{Lat: 0, Lon: 0, HeadingDeg: f64(360.5)}},
		{"heading low", NewFix{Lat: 0, Lon: 0, HeadingDeg: f64(-1)}},
		{"battery high", NewFix{Lat: 0, Lon: 0, BatteryPct: in(101)}},
		{"battery low", NewFix{Lat: 0, Lon: 0, BatteryPct: in(-1)}},
		{"accuracy beyond the column", NewFix{Lat: 0, Lon: 0, AccuracyM: f64(1e7)}},
		{"altitude beyond the column", NewFix{Lat: 0, Lon: 0, AltitudeM: f64(-1e7)}},
		{"speed beyond the column", NewFix{Lat: 0, Lon: 0, SpeedMps: f64(1e5)}},
		{"bad device time", NewFix{Lat: 0, Lon: 0, DeviceTime: str("yesterday")}},
		{"metadata with a NUL", NewFix{Lat: 0, Lon: 0, Metadata: json.RawMessage(`{"a":"x\u0000y"}`)}},
		{"metadata with a NUL in a key", NewFix{Lat: 0, Lon: 0, Metadata: json.RawMessage(`{"a\u0000":[{"b":1}]}`)}},
		{"metadata array", NewFix{Lat: 0, Lon: 0, Metadata: json.RawMessage(`[1]`)}},
		{"metadata string", NewFix{Lat: 0, Lon: 0, Metadata: json.RawMessage(`"x"`)}},
		{"metadata broken", NewFix{Lat: 0, Lon: 0, Metadata: json.RawMessage(`{"a":`)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n, latest, err := s.InsertFixes(ctx, "p", []NewFix{good, c.bad})
			if !isValidation(err) || n != 0 || latest != nil {
				t.Fatalf("expected validation error, got n=%d latest=%v err=%v", n, latest, err)
			}
			if !strings.HasPrefix(err.Error(), "fix 1:") {
				t.Fatalf("error should name the fix: %v", err)
			}
		})
	}
	fixes, _ := s.ListFixes(ctx, "p", FixQuery{})
	if len(fixes) != 0 {
		t.Fatalf("nothing should have been inserted, got %d", len(fixes))
	}
	// Batch size limits.
	if _, _, err := s.InsertFixes(ctx, "p", nil); !isValidation(err) {
		t.Fatalf("empty batch: %v", err)
	}
	if _, _, err := s.InsertFixes(ctx, "p", make([]NewFix, MaxBatch+1)); !isValidation(err) {
		t.Fatalf("oversize batch: %v", err)
	}
	// Boundary values and null-ish metadata are accepted.
	mustInsert(t, s, "p",
		NewFix{Lat: 90, Lon: 180, HeadingDeg: f64(360), BatteryPct: in(100), AccuracyM: f64(0), SpeedMps: f64(0), AltitudeM: f64(-400)},
		NewFix{Lat: -90, Lon: -180, HeadingDeg: f64(0), BatteryPct: in(0), Metadata: json.RawMessage(" null ")},
		NewFix{Lat: 0, Lon: 0, Metadata: json.RawMessage("")},
		// The largest the columns hold, and a backslash that only looks like a NUL.
		NewFix{Lat: 0, Lon: 0, AccuracyM: f64(MaxMeters), AltitudeM: f64(-MaxMeters), SpeedMps: f64(MaxMPS), Metadata: json.RawMessage(`{"a":"\\u0000"}`)},
	)
	n, _, err := s.InsertFixes(ctx, "p", make([]NewFix, MaxBatch))
	if err != nil || n != MaxBatch {
		t.Fatalf("full batch: n=%d err=%v", n, err)
	}
}

func TestListFixesRangeAndLimit(t *testing.T) {
	s := openTest(t)
	mustEntity(t, s, "p", "P", "")
	// Three batches at distinct receive times.
	var times []time.Time
	for i := 0; i < 3; i++ {
		at := base.Add(time.Duration(i) * time.Minute)
		batch(t, s, "p", at, NewFix{Lat: float64(i), Lon: 0}, NewFix{Lat: float64(i), Lon: 1})
		times = append(times, at)
	}
	all, err := s.ListFixes(ctx, "p", FixQuery{})
	if err != nil || len(all) != 6 {
		t.Fatalf("all: %d %v", len(all), err)
	}
	for i := 1; i < len(all); i++ {
		if all[i].ID <= all[i-1].ID || all[i].ReceivedAt < all[i-1].ReceivedAt {
			t.Fatalf("not ordered: %+v", all)
		}
	}
	// from is inclusive: the second batch's exact time keeps it.
	mid, _ := s.ListFixes(ctx, "p", FixQuery{From: times[1]})
	if len(mid) != 4 || mid[0].Lat != 1 {
		t.Fatalf("from: %+v", mid)
	}
	// to is exclusive: the third batch's exact time drops it.
	upto, _ := s.ListFixes(ctx, "p", FixQuery{To: times[2]})
	if len(upto) != 4 || upto[3].Lat != 1 {
		t.Fatalf("to: %+v", upto)
	}
	both, _ := s.ListFixes(ctx, "p", FixQuery{From: times[1], To: times[2]})
	if len(both) != 2 || both[0].Lat != 1 || both[1].Lat != 1 {
		t.Fatalf("from+to: %+v", both)
	}
	lim, _ := s.ListFixes(ctx, "p", FixQuery{Limit: 3})
	if len(lim) != 3 || lim[2].ID != 3 {
		t.Fatalf("limit: %+v", lim)
	}
	for _, bad := range []int{-1, MaxLimit + 1} {
		if _, err := s.ListFixes(ctx, "p", FixQuery{Limit: bad}); !isValidation(err) {
			t.Fatalf("limit %d: %v", bad, err)
		}
	}
}

// Times are kept to the second and measurements to the decimal places
// their columns have: what comes back is what was sent, rounded.
func TestWholeSecondsAndRounding(t *testing.T) {
	s := openTest(t)
	mustEntity(t, s, "p", "P", "")
	f := mustInsert(t, s, "p", NewFix{
		DeviceTime: str("2026-10-22T18:00:00.987+02:00"),
		Lat:        45.123456789, Lon: -73.987654321,
		AccuracyM: f64(4.567), AltitudeM: f64(-12.344), SpeedMps: f64(13.8888), HeadingDeg: f64(359.994),
		Metadata: json.RawMessage(`{ "b" : 1, "a" : { "c" : [ 1, 2.50, "x y" ] } }`),
	})
	if *f.DeviceTime != "2026-10-22T16:00:00Z" {
		t.Errorf("device_time: %s", *f.DeviceTime)
	}
	if ts, err := time.Parse(time.RFC3339, f.ReceivedAt); err != nil || ts.Nanosecond() != 0 || time.Since(ts).Abs() > time.Minute {
		t.Errorf("received_at: %s %v", f.ReceivedAt, err)
	}
	if f.Lat != 45.1234568 || f.Lon != -73.9876543 {
		t.Errorf("position: %v, %v", f.Lat, f.Lon)
	}
	if *f.AccuracyM != 4.57 || *f.AltitudeM != -12.34 || *f.SpeedMps != 13.89 || *f.HeadingDeg != 359.99 {
		t.Errorf("measurements: %v %v %v %v", *f.AccuracyM, *f.AltitudeM, *f.SpeedMps, *f.HeadingDeg)
	}
	// The same JSON object, compact; the order of its keys is the database's.
	if string(f.Metadata) != `{"a":{"c":[1,2.50,"x y"]},"b":1}` {
		t.Errorf("metadata: %s", f.Metadata)
	}
	if _, err := ParseTime("2026-10-22T18:00:00.123+02:00"); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseTime("2026-10-22 18:00:00"); err == nil {
		t.Fatal("space-separated time should not parse")
	}
}

// An entity's icon and colour are null in the table when it has none, and ""
// to the clients, as they always were.
func TestEntityIconAndColorStored(t *testing.T) {
	s := openTest(t)
	mustEntity(t, s, "p", "P", "")
	var icon, color *string
	read := func() {
		t.Helper()
		if err := s.Pool.QueryRow(ctx, `SELECT Icon, Color FROM Entities WHERE Key = 'p'`).Scan(&icon, &color); err != nil {
			t.Fatal(err)
		}
	}
	if read(); icon != nil || color != nil {
		t.Fatalf("a new entity: icon %v, colour %v", icon, color)
	}
	e, err := s.PutEntity(ctx, "p", EntityPatch{Icon: str("special_star"), Color: str("#AABBCC")})
	if err != nil || e.Icon != "special_star" || e.Color != "#aabbcc" {
		t.Fatalf("set: %+v %v", e, err)
	}
	if read(); icon == nil || *icon != "special_star" || color == nil || *color != "#aabbcc" {
		t.Fatalf("stored: icon %v, colour %v", icon, color)
	}
	e, err = s.PutEntity(ctx, "p", EntityPatch{Icon: str(""), Color: str("")})
	if err != nil || e.Icon != "" || e.Color != "" {
		t.Fatalf("cleared: %+v %v", e, err)
	}
	if read(); icon != nil || color != nil {
		t.Fatalf("cleared, stored: icon %v, colour %v", icon, color)
	}
	if _, err := s.PutEntity(ctx, "p", EntityPatch{Name: str("a\x00b")}); !isValidation(err) {
		t.Fatalf("a NUL in a name: %v", err)
	}
}

// The server id is made with the schema and stays.
func TestServerID(t *testing.T) {
	s := openTest(t)
	id, err := s.ServerID(ctx)
	if err != nil || len(id) != 36 {
		t.Fatalf("server id: %q %v", id, err)
	}
	if _, err := db.Migrate(ctx, s.Pool); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.ServerID(ctx); again != id {
		t.Fatalf("server id changed: %s -> %s", id, again)
	}
	if other, _ := openTest(t).ServerID(ctx); other == id {
		t.Fatal("two installations share a server id")
	}
}

// Requests run at once. Phones retry, so the same entity may be made twice
// together; and a batch of fixes may arrive while its entity is being
// deleted. Neither may end in anything but an answer the client understands.
func TestConcurrentWrites(t *testing.T) {
	s := openTest(t)
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.UpsertEntity(ctx, "same", "Same", ""); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("making one entity sixteen times at once: %v", err)
	}
	if es, _ := s.ListEntities(ctx); len(es) != 1 {
		t.Fatalf("entities: %+v", es)
	}

	// Batches against deletes of their entity: each insert either lands
	// whole or finds no entity; each delete finds the entity or does not.
	errs = make(chan error, 256)
	for round := 0; round < 20; round++ {
		mustEntity(t, s, "p", "P", "")
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, _, err := s.InsertFixes(ctx, "p", []NewFix{{Lat: 1, Lon: 1}, {Lat: 2, Lon: 2}}); err != nil && !errors.Is(err, ErrNotFound) {
					errs <- err
				}
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.DeleteEntity(ctx, "p"); err != nil && !errors.Is(err, ErrNotFound) {
				errs <- err
			}
		}()
		wg.Wait()
		if _, err := s.DeleteEntity(ctx, "p"); err != nil && !errors.Is(err, ErrNotFound) {
			t.Fatalf("round %d: %v", round, err)
		}
	}
	close(errs)
	for err := range errs {
		t.Errorf("fixes arriving while their entity is deleted: %v", err)
	}
	var orphans int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM Fixes`).Scan(&orphans); err != nil || orphans != 0 {
		t.Fatalf("fixes left without an entity: %d %v", orphans, err)
	}
}

// What PostgreSQL refuses of a client's value is the client's mistake (400),
// not the server's (500): a phone drops a fix that is refused and would send
// one that "failed" for ever.
func TestRefusedValuesAreValidationErrors(t *testing.T) {
	s := openTest(t)
	mustEntity(t, s, "p", "P", "")
	// A number in metadata beyond what jsonb holds gets past the store's own
	// checks.
	huge := json.RawMessage(`{"n":1e999999}`)
	if _, _, err := s.InsertFixes(ctx, "p", []NewFix{{Lat: 1, Lon: 1, Metadata: huge}}); !isValidation(err) {
		t.Fatalf("a number jsonb cannot hold: %v", err)
	}
	if fixes, _ := s.ListFixes(ctx, "p", FixQuery{}); len(fixes) != 0 {
		t.Fatalf("something was stored: %+v", fixes)
	}
}

// Whose an entity is: a user of the portal (Core's Users), or nobody's.
func TestEntityOwner(t *testing.T) {
	s := openTest(t)
	robin, sam := burrow.AddUser(t, s.Pool, "Robin"), burrow.AddUser(t, s.Pool, "Sam")
	owner := func(id int64) EntityPatch { return EntityPatch{Owner: &id} }

	// A phone makes its entity without saying whose it is: nobody's.
	e := mustEntity(t, s, "p", "Phone", "")
	if e.OwnerID != nil {
		t.Fatalf("a new entity's owner: %v", *e.OwnerID)
	}
	exec(t, s, `UPDATE Entities SET Updated_UTC = Updated_UTC - interval '1 hour'`)
	before, _ := s.GetEntity(ctx, "p")

	// Someone says whose it is; that is a change.
	e, err := s.PutEntity(ctx, "p", owner(robin))
	if err != nil || e.OwnerID == nil || *e.OwnerID != robin || e.Name != "Phone" {
		t.Fatalf("give it to Robin: %+v %v", e, err)
	}
	if e.UpdatedAt == before.UpdatedAt {
		t.Error("updated_at did not move when the owner changed")
	}
	// The same again is not.
	exec(t, s, `UPDATE Entities SET Updated_UTC = Updated_UTC - interval '1 hour'`)
	before, _ = s.GetEntity(ctx, "p")
	if e, err := s.PutEntity(ctx, "p", owner(robin)); err != nil || e.UpdatedAt != before.UpdatedAt {
		t.Fatalf("the same owner again: %+v %v (was %s)", e, err, before.UpdatedAt)
	}
	// The phone's own PUTs (a name, an icon) leave the owner alone.
	if e, err := s.PutEntity(ctx, "p", EntityPatch{Name: str("Robin's phone"), Icon: str("special_star")}); err != nil || e.OwnerID == nil || *e.OwnerID != robin {
		t.Fatalf("after a rename: %+v %v", e, err)
	}
	if e, err := s.UpsertEntity(ctx, "p", "Robin's phone", ""); err != nil || e.OwnerID == nil || *e.OwnerID != robin {
		t.Fatalf("after an upsert: %+v %v", e, err)
	}
	// It is in the list too, and another's can be made with its owner.
	if e, err := s.PutEntity(ctx, "q", EntityPatch{Name: str("Sam's"), Owner: &sam}); err != nil || e.OwnerID == nil || *e.OwnerID != sam {
		t.Fatalf("an entity made with an owner: %+v %v", e, err)
	}
	es, err := s.ListEntities(ctx)
	if err != nil || len(es) != 2 || *es[0].OwnerID != robin || *es[1].OwnerID != sam {
		t.Fatalf("list: %+v %v", es, err)
	}

	// A user there is not, or a number that is none: refused, nothing changed.
	for _, id := range []int64{9999, -1, MaxUserID + 1, 1 << 40} {
		if _, err := s.PutEntity(ctx, "p", owner(id)); !isValidation(err) || !strings.Contains(err.Error(), "owner_id") {
			t.Errorf("owner %d: %v", id, err)
		}
		if _, err := s.PutEntity(ctx, "new", EntityPatch{Name: str("New"), Owner: &id}); !isValidation(err) {
			t.Errorf("a new entity with owner %d: %v", id, err)
		}
	}
	if _, err := s.GetEntity(ctx, "new"); err != ErrNotFound {
		t.Errorf("the entity with an owner there is not was made: %v", err)
	}
	if e, _ := s.GetEntity(ctx, "p"); e.OwnerID == nil || *e.OwnerID != robin {
		t.Fatalf("after the refusals: %+v", e)
	}

	// The portal cannot delete a user who owns an entity (as with the other
	// apps' owners), until it is given away or deleted.
	if _, err := s.Pool.Exec(ctx, `DELETE FROM Users WHERE ID = $1`, robin); err == nil || !strings.Contains(err.Error(), "fk_entities_owner_id") {
		t.Fatalf("deleting a user who owns an entity: %v", err)
	}
	if e, err := s.PutEntity(ctx, "p", owner(NoOwner)); err != nil || e.OwnerID != nil {
		t.Fatalf("make it nobody's: %+v %v", e, err)
	}
	exec(t, s, `DELETE FROM Users WHERE ID = $1`, robin)
	if _, err := s.DeleteEntity(ctx, "q"); err != nil {
		t.Fatal(err)
	}
	exec(t, s, `DELETE FROM Users WHERE ID = $1`, sam)
}
