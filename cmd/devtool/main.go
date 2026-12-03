// Command devtool prepares throwaway databases for development and the
// browser tests. It is not part of the installed service.
//
//	go run ./cmd/devtool reset <database-url> [schema]   an empty tracker schema, and the demo users
//	go run ./cmd/devtool demo  <database-url> [schema]   the same, filled with made-up entities and tracks
//
// A scratch database is laid out as the real one is: schema core with the
// portal's tables (the users), as Burrow's own migrations make it, and beside
// it the tracker's (schema "tracker", unless another is named: the browser
// tests give each browser's installation one of its own in the one
// database). Both commands drop and re-make the tracker's schema; Core is
// made when it is missing and otherwise left alone, with the users -dev-user
// can name added to it: Alex (an admin) and Jordan. Here one role owns both
// schemas, so users can be put straight into Core, which in production only
// the portal can.
//
// The made-up data cannot come through the API: it stamps every fix with the
// time it arrives, and a history worth looking at has to have been received
// over weeks. It is the same on every run but for its times, which are laid
// out back from now, so that "latest" is recent whenever it is loaded:
//
//	Alex      Alex's phone, 30 days: home, a commute on weekdays, a walk at the weekend; latest a minute ago, moving
//	Jordan    Jordan's phone, 7 days, with an afternoon of fixes that were queued and arrived that evening; latest 3 hours ago
//	VE2XYZ-9  an APRS station (another source, and nobody's), on a drive; latest some twenty minutes ago
//	Spare     a phone that has registered and never reported, and that nobody has said is theirs
//
// Every command refuses to touch a database whose name does not end in _dev,
// _test or _e2e, so a slip of the hand cannot wipe the real tracker.
package main

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lopezec007/burrow/core"

	"tracker/internal/db"
	"tracker/internal/store"
)

// demoUsers are the people a scratch database has: who `make run` and the
// browser tests can be (-dev-user).
var demoUsers = []string{"Alex", "Jordan"}

// setupLock keeps two devtools from making the Core schema of one database
// at once (the browser tests start an installation per browser together).
const setupLock = 0x54524b44 // "TRKD"

var schemaRE = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

type fix struct {
	received, device time.Time
	lat, lon         float64
	acc, alt         float64
	speed, heading   *float64
	battery          int
	meta             string
}

type place struct{ lat, lon float64 }

var (
	home   = place{45.5231, -73.5817} // the Plateau
	work   = place{45.5017, -73.5673} // downtown
	park   = place{45.5048, -73.5878} // Mount Royal
	jHome  = place{45.4706, -73.6130}
	jShop  = place{45.4947, -73.5790}
	aprsA  = place{45.5580, -73.7240}
	aprsB  = place{45.6480, -73.4980}
	metreN = 1.0 / 111320.0 // degrees of latitude per metre
)

func main() {
	if len(os.Args) < 3 || len(os.Args) > 4 || (os.Args[1] != "reset" && os.Args[1] != "demo") {
		fmt.Fprintln(os.Stderr, "usage: devtool reset <database-url> [schema]\n       devtool demo  <database-url> [schema]")
		os.Exit(2)
	}
	schema := "tracker"
	if len(os.Args) == 4 {
		schema = os.Args[3]
	}
	if err := run(context.Background(), os.Args[1], os.Args[2], schema); err != nil {
		fmt.Fprintln(os.Stderr, "devtool:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cmd, dsn, schema string) error {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return err
	}
	name := cfg.ConnConfig.Database
	if !strings.HasSuffix(name, "_dev") && !strings.HasSuffix(name, "_test") && !strings.HasSuffix(name, "_e2e") {
		return fmt.Errorf("refusing to touch database %q: its name must end in _dev, _test or _e2e", name)
	}
	if !schemaRE.MatchString(schema) || schema == db.CoreSchema || schema == "public" {
		return fmt.Errorf("%q cannot be the tracker's schema", schema)
	}
	pool, err := db.Open(ctx, dsn, db.SearchPath(schema))
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := setup(ctx, dsn, pool, schema); err != nil {
		return err
	}
	if cmd == "reset" {
		fmt.Printf("reset schema %s of %s (users: %s)\n", schema, name, strings.Join(demoUsers, ", "))
		return nil
	}
	entities, fixes, err := demo(ctx, pool)
	if err != nil {
		return err
	}
	fmt.Printf("schema %s of %s: %d entities, %d fixes (users: %s)\n", schema, name, entities, fixes, strings.Join(demoUsers, ", "))
	return nil
}

// setup leaves the database with a Core schema that has the demo users and
// an empty, migrated tracker schema.
func setup(ctx context.Context, dsn string, pool *pgxpool.Pool, schema string) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, int64(setupLock)); err != nil {
		return err
	}
	defer conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, int64(setupLock))

	// Core as the portal makes it: with its schema alone in the search path.
	if _, err := conn.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+db.CoreSchema); err != nil {
		return err
	}
	corePool, err := db.Open(ctx, dsn, db.CoreSchema)
	if err != nil {
		return err
	}
	defer corePool.Close()
	if _, err := core.Migrate(ctx, corePool); err != nil {
		return fmt.Errorf("the Core schema: %w", err)
	}
	for _, name := range demoUsers {
		if _, err := corePool.Exec(ctx, `INSERT INTO Users (Name) SELECT $1::varchar
			WHERE NOT EXISTS (SELECT 1 FROM Users WHERE lower(Name) = lower($1::varchar))`, name); err != nil {
			return fmt.Errorf("user %q: %w", name, err)
		}
	}
	if _, err := corePool.Exec(ctx, `UPDATE Users SET Is_Admin = true
		WHERE ID = (SELECT MIN(ID) FROM Users WHERE NOT Is_Virtual) AND NOT EXISTS (SELECT 1 FROM Users WHERE Is_Admin)`); err != nil {
		return err
	}

	// The tracker's own, from nothing.
	if _, err := conn.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		return err
	}
	_, err = db.Migrate(ctx, pool)
	return err
}

// demo fills the (empty) schema with the made-up entities and their tracks.
func demo(ctx context.Context, pool *pgxpool.Pool) (entities int, fixes int64, err error) {
	// The entities as a phone would make them; the fixes go in beside the
	// store, with receive times of their own.
	st := store.New(pool)
	made := []struct{ id, name, source, color, owner string }{
		{"phone-alex", "Alex", "phone", "#1e88e5", "Alex"},
		{"phone-jordan", "Jordan", "phone", "", "Jordan"},
		{"aprs-ve2xyz-9", "VE2XYZ-9", "aprs", "", ""},
		{"phone-spare", "Spare", "phone", "", ""},
	}
	for _, e := range made {
		p := store.EntityPatch{Name: &e.name, Source: &e.source, Color: &e.color}
		if e.owner != "" {
			u, err := core.UserByName(ctx, pool, e.owner)
			if err != nil {
				return 0, 0, fmt.Errorf("user %s: %w", e.owner, err)
			}
			p.Owner = &u.ID
		}
		if _, err := st.PutEntity(ctx, e.id, p); err != nil {
			return 0, 0, err
		}
	}
	now := time.Now().UTC().Truncate(time.Second)
	rng := rand.New(rand.NewPCG(7, 11))
	// In a fixed order: the tracks draw on one sequence of random numbers.
	for _, t := range []struct {
		id    string
		fixes []fix
	}{
		{"phone-alex", alex(now, rng)},
		{"phone-jordan", jordan(now, rng)},
		{"aprs-ve2xyz-9", aprs(now, rng)},
	} {
		n, err := insert(ctx, pool, t.id, t.fixes)
		if err != nil {
			return 0, 0, err
		}
		fixes += n
	}
	return len(made), fixes, nil
}

// insert adds an entity's fixes, in order, each with the receive time it is
// given (which is what the API cannot do).
func insert(ctx context.Context, pool *pgxpool.Pool, entity string, fixes []fix) (int64, error) {
	var row int32
	if err := pool.QueryRow(ctx, `SELECT ID FROM Entities WHERE Key = $1`, entity).Scan(&row); err != nil {
		return 0, err
	}
	opt := func(v *float64) any {
		if v == nil {
			return nil
		}
		return *v
	}
	return pool.CopyFrom(ctx, pgx.Identifier{"fixes"},
		[]string{"entity_id", "received_utc", "device_utc", "latitude", "longitude",
			"accuracy_meters", "altitude_meters", "speed_mps", "heading_degrees", "battery_percent", "metadata"},
		pgx.CopyFromSlice(len(fixes), func(i int) ([]any, error) {
			f := fixes[i]
			var meta any
			if f.meta != "" {
				meta = f.meta
			}
			return []any{row, f.received, f.device, f.lat, f.lon, f.acc, f.alt, opt(f.speed), opt(f.heading), int16(f.battery), meta}, nil
		}))
}

// near is a place as a phone lying there reports it: a few metres off.
func near(p place, rng *rand.Rand, metres float64) (float64, float64) {
	return p.lat + rng.NormFloat64()*metres*metreN, p.lon + rng.NormFloat64()*metres*metreN/math.Cos(p.lat*math.Pi/180)
}

func bearing(a, b place) float64 {
	dLon := (b.lon - a.lon) * math.Pi / 180
	la, lb := a.lat*math.Pi/180, b.lat*math.Pi/180
	deg := math.Atan2(math.Sin(dLon)*math.Cos(lb), math.Cos(la)*math.Sin(lb)-math.Sin(la)*math.Cos(lb)*math.Cos(dLon)) * 180 / math.Pi
	return math.Mod(deg+360, 360)
}

func metres(a, b place) float64 {
	dLat := (b.lat - a.lat) / metreN
	dLon := (b.lon - a.lon) / metreN * math.Cos(a.lat*math.Pi/180)
	return math.Hypot(dLat, dLon)
}

// stay is a phone lying at p from start to end: a heartbeat every 15 minutes.
func stay(out []fix, p place, start, end time.Time, rng *rand.Rand, battery *float64, provider string) []fix {
	for t := start; t.Before(end); t = t.Add(15 * time.Minute) {
		lat, lon := near(p, rng, 6)
		*battery = math.Max(5, *battery-0.4)
		out = append(out, fix{received: t.Add(2 * time.Second), device: t, lat: lat, lon: lon,
			acc: 8 + rng.Float64()*14, alt: 40 + rng.Float64()*6, battery: int(*battery), meta: `{"provider":"` + provider + `"}`})
	}
	return out
}

// travel is a phone going from a to b at about mps, starting at start: a fix
// every two minutes, with a speed and a heading. It returns when it arrives.
func travel(out []fix, a, b place, start time.Time, mps float64, rng *rand.Rand, battery *float64) ([]fix, time.Time) {
	dist := metres(a, b)
	steps := int(math.Max(2, dist/mps/120))
	head := bearing(a, b)
	for i := 1; i <= steps; i++ {
		k := float64(i) / float64(steps)
		// A bend in the middle, so the way there is not a ruler's line.
		bend := math.Sin(k*math.Pi) * 0.0015
		at := place{a.lat + (b.lat-a.lat)*k + bend, a.lon + (b.lon-a.lon)*k - bend}
		lat, lon := near(at, rng, 3)
		t := start.Add(time.Duration(i) * 2 * time.Minute)
		speed, heading := mps*(0.8+rng.Float64()*0.4), math.Mod(head+rng.NormFloat64()*12+360, 360)
		*battery = math.Max(5, *battery-0.15)
		out = append(out, fix{received: t.Add(time.Second), device: t, lat: lat, lon: lon,
			acc: 5 + rng.Float64()*8, alt: 35 + rng.Float64()*30, speed: &speed, heading: &heading, battery: int(*battery), meta: `{"provider":"gps"}`})
	}
	return out, start.Add(time.Duration(steps) * 2 * time.Minute)
}

func alex(now time.Time, rng *rand.Rand) []fix {
	var out []fix
	day0 := now.Truncate(24 * time.Hour)
	for back := 29; back >= 0; back-- {
		day := day0.AddDate(0, 0, -back)
		battery := 100.0
		morning := day.Add(12*time.Hour + time.Duration(rng.IntN(40))*time.Minute) // UTC: early morning in Montreal
		out = stay(out, home, day, morning, rng, &battery, "network")
		var arrive time.Time
		if wd := day.Weekday(); wd == time.Saturday || wd == time.Sunday {
			out, arrive = travel(out, home, park, morning, 1.4, rng, &battery)
			out = stay(out, park, arrive, arrive.Add(90*time.Minute), rng, &battery, "gps")
			out, arrive = travel(out, park, home, arrive.Add(90*time.Minute), 1.4, rng, &battery)
		} else {
			out, arrive = travel(out, home, work, morning, 4.5, rng, &battery)
			evening := day.Add(21*time.Hour + time.Duration(rng.IntN(50))*time.Minute)
			out = stay(out, work, arrive, evening, rng, &battery, "network")
			out, arrive = travel(out, work, home, evening, 4.5, rng, &battery)
		}
		out = stay(out, home, arrive, day.Add(24*time.Hour), rng, &battery, "network")
	}
	// Nothing from the future; and the newest is a minute old, on the move.
	out = upTo(out, now.Add(-10*time.Minute))
	last := out[len(out)-1]
	battery := float64(last.battery)
	out, _ = travel(out, place{last.lat, last.lon}, park, now.Add(-9*time.Minute), 1.5, rng, &battery)
	return upTo(out, now.Add(-time.Minute))
}

func jordan(now time.Time, rng *rand.Rand) []fix {
	var out []fix
	day0 := now.Truncate(24 * time.Hour)
	for back := 6; back >= 0; back-- {
		day := day0.AddDate(0, 0, -back)
		battery := 90.0
		noon := day.Add(16 * time.Hour)
		out = stay(out, jHome, day, noon, rng, &battery, "network")
		var arrive time.Time
		from := len(out)
		out, arrive = travel(out, jHome, jShop, noon, 3.5, rng, &battery)
		out = stay(out, jShop, arrive, arrive.Add(2*time.Hour), rng, &battery, "gps")
		out, arrive = travel(out, jShop, jHome, arrive.Add(2*time.Hour), 3.5, rng, &battery)
		if back == 2 {
			// No connection that afternoon: the phone queued the fixes and sent them all when it was home.
			for i := from; i < len(out); i++ {
				out[i].received = arrive.Add(5 * time.Minute)
			}
		}
		out = stay(out, jHome, arrive, day.Add(24*time.Hour), rng, &battery, "network")
	}
	return upTo(out, now.Add(-3*time.Hour))
}

func aprs(now time.Time, rng *rand.Rand) []fix {
	battery := 100.0
	out, _ := travel(nil, aprsA, aprsB, now.Add(-34*time.Minute), 22, rng, &battery)
	for i := range out {
		out[i].meta = `{"path":"WIDE1-1,WIDE2-1","comment":"mobile"}`
	}
	return upTo(out, now.Add(-20*time.Minute))
}

// upTo drops the fixes received after t.
func upTo(fixes []fix, t time.Time) []fix {
	out := fixes[:0]
	for _, f := range fixes {
		if !f.received.After(t) {
			out = append(out, f)
		}
	}
	return out
}
