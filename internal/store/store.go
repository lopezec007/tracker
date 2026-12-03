// Package store is the tracker's persistence layer, over PostgreSQL.
//
// The tables are in the tracker's own schema of the database it shares with
// the Burrow portal (internal/db/migrations). Timestamps are *_UTC columns,
// whole seconds, and leave here as RFC 3339 UTC strings
// ("2026-12-03T18:30:00Z"). What is measured is numeric with a fixed number
// of decimal places (seven for a position, two for the rest): a value with
// more is rounded when it is stored, and one too large for its column is
// refused like any other invalid value.
//
// An entity has two identifiers. The one its source gave it (a phone makes
// one up) is what the API and this package's callers know it by: Entity.ID
// here, the Key column there. The table's own ID is a number that only the
// Fixes rows use, and does not leave this package.
//
// The store is the single write path for every position source. The HTTP API
// calls UpsertEntity and InsertFixes on behalf of phones; a future APRS or
// ADS-B ingester running inside the same binary would call the same two
// methods with its own source and metadata. Nothing here is phone-specific.
//
// Nothing is pruned by the store itself; what goes, goes because someone
// asked through DeleteFixes or DeleteEntity (the web UI).
//
// Concurrency. Requests run at once, each on a connection of its own. What
// adds fixes to an entity holds a lock on the entity's row that only
// deleting the entity conflicts with, so a delete never finds a fix arriving
// under it: it waits for the batch, or the batch finds the entity gone.
package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SourcePhone is the source of entities created by the Android app, and the
// default when a client does not say.
const SourcePhone = "phone"

// Limits on batches and history queries.
const (
	MaxBatch     = 500   // fixes per InsertFixes call
	DefaultLimit = 1000  // fixes returned by ListFixes when no limit is given
	MaxLimit     = 10000 // largest limit ListFixes accepts
	MaxName      = 64    // characters in an entity name
)

// The largest values the columns of a fix hold (numeric(9,2) and
// numeric(7,2), with room for rounding): far beyond anything on or around
// the Earth, so they only ever refuse nonsense.
const (
	MaxMeters = 9_999_999 // accuracy_m, and altitude_m either side of zero
	MaxMPS    = 99_999    // speed_mps
)

var (
	validID     = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	validSource = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	validIcon   = regexp.MustCompile(`^[a-z0-9_]{0,64}$`)
	validColor  = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

// ValidationError is returned for client-caused failures (HTTP 400).
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

func verr(format string, a ...any) error { return &ValidationError{Msg: fmt.Sprintf(format, a...)} }

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("not found")

// Entity is anything with a position: a phone, or later an APRS station or
// an aircraft. Icon is the name of an OsmAnd built-in icon and Color a
// "#rrggbb" string; both are "" for the client's default. Latest is its most
// recent fix by received_at (then id), or nil if it has none.
type Entity struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Source string `json:"source"`
	Icon   string `json:"icon"`
	Color  string `json:"color"`
	// OwnerID is the portal user whose entity this is (Core's Users.ID);
	// nil is nobody's.
	OwnerID   *int64 `json:"owner_id"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	Latest    *Fix   `json:"latest"`
}

// EntityPatch is the input for PutEntity: nil fields are left as they are
// (Name is required when the entity does not exist yet).
type EntityPatch struct {
	Name   *string
	Source *string
	Icon   *string
	Color  *string
	// Owner, when not nil, sets whose the entity is: a user's id, or
	// NoOwner for nobody's.
	Owner *int64
}

// NoOwner in EntityPatch.Owner makes an entity nobody's.
const NoOwner int64 = 0

// MaxUserID is the greatest id a user of the portal can have (Users.ID is a
// smallint).
const MaxUserID = math.MaxInt16

// Fix is one position report as exposed by the API. Nullable fields are
// pointers and are emitted as explicit null.
type Fix struct {
	ID         int64           `json:"id"`
	EntityID   string          `json:"entity_id"`
	ReceivedAt string          `json:"received_at"`
	DeviceTime *string         `json:"device_time"`
	Lat        float64         `json:"lat"`
	Lon        float64         `json:"lon"`
	AccuracyM  *float64        `json:"accuracy_m"`
	AltitudeM  *float64        `json:"altitude_m"`
	SpeedMps   *float64        `json:"speed_mps"`
	HeadingDeg *float64        `json:"heading_deg"`
	BatteryPct *int            `json:"battery_pct"`
	Metadata   json.RawMessage `json:"metadata"`
}

// NewFix is the input for InsertFixes. DeviceTime is an RFC 3339 string (any
// offset; it is stored in UTC, to the second) and Metadata a JSON object;
// nil (or the JSON null) means not provided.
type NewFix struct {
	DeviceTime *string
	Lat        float64
	Lon        float64
	AccuracyM  *float64
	AltitudeM  *float64
	SpeedMps   *float64
	HeadingDeg *float64
	BatteryPct *int
	Metadata   json.RawMessage
}

// Store is the tracker's data in one schema of a PostgreSQL database.
type Store struct {
	// Pool is the connection pool; its sessions' search path starts with the
	// tracker's schema.
	Pool *pgxpool.Pool
}

// New makes a store over a pool opened with db.Open, whose schema has been
// migrated.
func New(pool *pgxpool.Pool) *Store { return &Store{Pool: pool} }

// querier is what a query needs of a connection: the pool and a transaction
// both have it.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// refused turns PostgreSQL's refusal of a value (a data exception such as a
// number too large for its column or JSON it cannot hold, or a failed CHECK)
// into a ValidationError: it is the client's value that is wrong, and a
// phone must be told so (400) rather than asked to try again later (500),
// or it would send the same fix for ever. Any other error is returned as it
// is.
func refused(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && (strings.HasPrefix(pe.Code, "22") || pe.Code == "23514") {
		return verr("a value cannot be stored: %s", pe.Message)
	}
	return err
}

// ServerID is the UUID that identifies this installation to clients; it is
// made when the schema is (and carried over by an import), and never
// changes.
func (s *Store) ServerID(ctx context.Context) (string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `SELECT Value FROM Settings WHERE Name = 'server_id'`).Scan(&id)
	return id, err
}

// ---------------------------------------------------------------- timestamps

// ParseTime parses an RFC 3339 timestamp from a client (any offset, optional
// fraction) into UTC.
func ParseTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// stamp is a *_UTC column's value as the API writes it.
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func stampPtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := stamp(*t)
	return &s
}

// ---------------------------------------------------------------- entities

// UpsertEntity creates the entity, or renames it if it exists, leaving icon
// and colour alone. See PutEntity for the rules.
func (s *Store) UpsertEntity(ctx context.Context, id, name, source string) (*Entity, error) {
	p := EntityPatch{Name: &name}
	if source != "" {
		p.Source = &source
	}
	return s.PutEntity(ctx, id, p)
}

// PutEntity creates or updates the entity. A nil field of the patch is left
// as it is; an empty Icon or Color clears it. Name is required to create an
// entity. Source defaults to "phone" on creation and cannot change
// afterwards (an empty or nil Source means "leave as is"). Owner is a user of
// the portal, or NoOwner; a user there is not is a ValidationError.
// updated_at moves only when something actually changes.
func (s *Store) PutEntity(ctx context.Context, id string, p EntityPatch) (*Entity, error) {
	if !validID.MatchString(id) {
		return nil, verr("id must be 1 to 64 characters of A-Z, a-z, 0-9, '.', '_' or '-'")
	}
	if p.Name != nil {
		n := strings.TrimSpace(*p.Name)
		if c := utf8.RuneCountInString(n); c == 0 || c > MaxName {
			return nil, verr("name is required and must be at most %d characters", MaxName)
		}
		if !utf8.ValidString(n) || strings.ContainsRune(n, 0) {
			return nil, verr("name must be valid text, without NUL characters")
		}
		p.Name = &n
	}
	if p.Source != nil && *p.Source != "" && !validSource.MatchString(*p.Source) {
		return nil, verr("source must be 1 to 32 characters of a-z, 0-9, '_' or '-'")
	}
	if p.Icon != nil && !validIcon.MatchString(*p.Icon) {
		return nil, verr("icon must be at most 64 characters of a-z, 0-9 or '_'")
	}
	if p.Color != nil && *p.Color != "" {
		if !validColor.MatchString(*p.Color) {
			return nil, verr("color must be \"#rrggbb\" or empty")
		}
		c := strings.ToLower(*p.Color)
		p.Color = &c
	}
	if p.Owner != nil && (*p.Owner < 0 || *p.Owner > MaxUserID) {
		return nil, noUser(*p.Owner)
	}

	type row struct {
		Name, Source, Icon, Color string
		Owner                     int64 // NoOwner for none
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		for attempt := 0; ; attempt++ {
			var rowID int32
			var cur row
			err := tx.QueryRow(ctx, `SELECT ID, Name, Source, COALESCE(Icon, ''), COALESCE(Color, ''), COALESCE(Owner_ID, 0)
				FROM Entities WHERE Key = $1 FOR UPDATE`, id).Scan(&rowID, &cur.Name, &cur.Source, &cur.Icon, &cur.Color, &cur.Owner)
			if err == nil {
				if p.Source != nil && *p.Source != "" && *p.Source != cur.Source {
					return verr("source cannot be changed (entity %s is %q)", id, cur.Source)
				}
				next := cur
				if p.Name != nil {
					next.Name = *p.Name
				}
				if p.Icon != nil {
					next.Icon = *p.Icon
				}
				if p.Color != nil {
					next.Color = *p.Color
				}
				if p.Owner != nil {
					next.Owner = *p.Owner
				}
				if next == cur {
					return nil
				}
				_, err := tx.Exec(ctx, `UPDATE Entities SET Name = $2, Icon = NULLIF($3, ''), Color = NULLIF($4, ''),
						Owner_ID = NULLIF($5::int, 0), Updated_UTC = UTC_Now()
					WHERE ID = $1`, rowID, next.Name, next.Icon, next.Color, next.Owner)
				return ownerErr(err, next.Owner)
			}
			if !isNoRows(err) {
				return err
			}
			if p.Name == nil {
				return verr("name is required to create entity %s", id)
			}
			if attempt > 0 {
				return fmt.Errorf("entity %s was made and deleted again while this request was creating it", id)
			}
			source := SourcePhone
			if p.Source != nil && *p.Source != "" {
				source = *p.Source
			}
			icon, color := "", ""
			if p.Icon != nil {
				icon = *p.Icon
			}
			if p.Color != nil {
				color = *p.Color
			}
			owner := NoOwner
			if p.Owner != nil {
				owner = *p.Owner
			}
			// Two requests may be making the same entity at once (a phone
			// retrying): the second one's INSERT waits for the first and
			// then does nothing, and the loop treats what is there as
			// existing.
			tag, err := tx.Exec(ctx, `INSERT INTO Entities (Key, Name, Source, Icon, Color, Owner_ID)
				VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''), NULLIF($6::int, 0)) ON CONFLICT (Key) DO NOTHING`,
				id, *p.Name, source, icon, color, owner)
			if err != nil {
				return ownerErr(err, owner)
			}
			if tag.RowsAffected() == 1 {
				return nil
			}
		}
	})
	if err != nil {
		return nil, refused(err)
	}
	return s.GetEntity(ctx, id)
}

const entityCols = `e.ID, e.Key, e.Name, e.Source, COALESCE(e.Icon, ''), COALESCE(e.Color, ''), e.Owner_ID, e.Created_UTC, e.Updated_UTC`

// noUser is the refusal of an owner the portal does not have.
func noUser(id int64) error { return verr("owner_id: there is no user %d", id) }

// ownerErr turns the database's refusal of an owner (the foreign key to the
// portal's users) into the validation error it is.
func ownerErr(err error, owner int64) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23503" && pg.ConstraintName == "fk_entities_owner_id" {
		return noUser(owner)
	}
	return err
}

// scanEntity reads entityCols; the first value is the row's own number.
func scanEntity(r pgx.Row) (int32, *Entity, error) {
	var rowID int32
	var e Entity
	var created, updated time.Time
	if err := r.Scan(&rowID, &e.ID, &e.Name, &e.Source, &e.Icon, &e.Color, &e.OwnerID, &created, &updated); err != nil {
		return 0, nil, err
	}
	e.CreatedAt, e.UpdatedAt = stamp(created), stamp(updated)
	return rowID, &e, nil
}

// rowID is the number of the entity with this key in q, locked as lock says
// ("" for not at all); ErrNotFound when there is none.
func rowID(ctx context.Context, q querier, key, lock string) (int32, error) {
	var id int32
	err := q.QueryRow(ctx, `SELECT ID FROM Entities WHERE Key = $1 `+lock, key).Scan(&id)
	if isNoRows(err) {
		return 0, ErrNotFound
	}
	return id, err
}

// GetEntity returns the entity with its latest fix.
func (s *Store) GetEntity(ctx context.Context, id string) (*Entity, error) {
	row, e, err := scanEntity(s.Pool.QueryRow(ctx, `SELECT `+entityCols+` FROM Entities e WHERE e.Key = $1`, id))
	if isNoRows(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	e.Latest, err = latestFix(ctx, s.Pool, row, e.ID)
	return e, err
}

// ListEntities returns every entity, ordered by name then id, each with its
// latest fix.
func (s *Store) ListEntities(ctx context.Context) ([]Entity, error) {
	out := []Entity{}
	// Both queries see the same data: an entity deleted between them would
	// otherwise be listed without the fix it had.
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+entityCols+` FROM Entities e ORDER BY lower(e.Name), e.Key`)
		if err != nil {
			return err
		}
		at := map[int32]int{} // the row's number -> its place in out
		for rows.Next() {
			row, e, err := scanEntity(rows)
			if err != nil {
				rows.Close()
				return err
			}
			at[row] = len(out)
			out = append(out, *e)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		// Every entity's latest fix in one query: for each entity, the end of
		// its part of the index.
		rows, err = tx.Query(ctx, `SELECT e.ID, `+fixCols+`
			FROM Entities e CROSS JOIN LATERAL (
				SELECT * FROM Fixes WHERE Entity_ID = e.ID ORDER BY Received_UTC DESC, ID DESC LIMIT 1) f`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var row int32
			f, err := scanFix(rows, &row)
			if err != nil {
				return err
			}
			if i, ok := at[row]; ok {
				f.EntityID = out[i].ID
				out[i].Latest = f
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ---------------------------------------------------------------- fixes

// fixCols are a fix's columns as scanFix reads them, of a row called f. The
// numbers leave as float8: they are JSON numbers to the clients.
const fixCols = `f.ID, f.Received_UTC, f.Device_UTC, f.Latitude::float8, f.Longitude::float8,
	f.Accuracy_Meters::float8, f.Altitude_Meters::float8, f.Speed_MPS::float8, f.Heading_Degrees::float8,
	f.Battery_Percent, f.Metadata`

// scanFix reads fixCols, after whatever columns before go into. The entity's
// id is the caller's to fill in.
func scanFix(r pgx.Row, before ...any) (*Fix, error) {
	var f Fix
	var received time.Time
	var device *time.Time
	var battery *int16
	var meta []byte
	dest := append(before, &f.ID, &received, &device, &f.Lat, &f.Lon,
		&f.AccuracyM, &f.AltitudeM, &f.SpeedMps, &f.HeadingDeg, &battery, &meta)
	if err := r.Scan(dest...); err != nil {
		return nil, err
	}
	f.ReceivedAt = stamp(received)
	f.DeviceTime = stampPtr(device)
	if battery != nil {
		b := int(*battery)
		f.BatteryPct = &b
	}
	if meta != nil {
		// As the clients sent it: without the spaces jsonb's text form has.
		var buf bytes.Buffer
		if err := json.Compact(&buf, meta); err != nil {
			return nil, fmt.Errorf("fix %d: metadata: %w", f.ID, err)
		}
		f.Metadata = buf.Bytes()
	}
	return &f, nil
}

// latestFix returns the most recent fix of the entity whose row is number
// row and whose id is key: the greatest received_at, and among equals (a
// batch shares one receive time) the greatest id.
func latestFix(ctx context.Context, q querier, row int32, key string) (*Fix, error) {
	f, err := scanFix(q.QueryRow(ctx, `SELECT `+fixCols+` FROM Fixes f WHERE f.Entity_ID = $1
		ORDER BY f.Received_UTC DESC, f.ID DESC LIMIT 1`, row))
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f.EntityID = key
	return f, nil
}

// fixRow is a validated NewFix in its stored form.
type fixRow struct {
	NewFix
	deviceTime *time.Time
	metadata   *string
}

// hasNUL reports whether the JSON value v has a NUL character in a string
// or a key, which jsonb cannot hold.
func hasNUL(v any) bool {
	switch v := v.(type) {
	case string:
		return strings.ContainsRune(v, 0)
	case []any:
		for _, x := range v {
			if hasNUL(x) {
				return true
			}
		}
	case map[string]any:
		for k, x := range v {
			if strings.ContainsRune(k, 0) || hasNUL(x) {
				return true
			}
		}
	}
	return false
}

// CleanMetadata brings a fix's metadata into its stored form: nil for none
// (empty, or the JSON null), else the JSON object, compact. What is not a
// JSON object, or has a NUL character in it, is an error.
func CleanMetadata(raw json.RawMessage) (*string, error) {
	m := bytes.TrimSpace(raw)
	if len(m) == 0 || bytes.Equal(m, []byte("null")) {
		return nil, nil
	}
	var buf bytes.Buffer
	if m[0] != '{' || json.Compact(&buf, m) != nil {
		return nil, verr("metadata must be a JSON object or null")
	}
	// Only when there is an escape that could be one: decoding every fix's
	// metadata to look would cost more than everything else done with it.
	if bytes.Contains(m, []byte(`\u0000`)) {
		var v any
		dec := json.NewDecoder(bytes.NewReader(m))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil || hasNUL(v) {
			return nil, verr("metadata must not contain NUL characters")
		}
	}
	s := buf.String()
	return &s, nil
}

// within reports whether v is a number no further from zero than limit.
func within(v, limit float64) bool { return !math.IsNaN(v) && math.Abs(v) <= limit }

func (in *NewFix) validate() (fixRow, error) {
	r := fixRow{NewFix: *in}
	if in.DeviceTime != nil {
		t, err := ParseTime(*in.DeviceTime)
		if err != nil {
			return r, verr("device_time must be an RFC 3339 timestamp")
		}
		t = t.Truncate(time.Second)
		r.deviceTime = &t
	}
	if !within(in.Lat, 90) {
		return r, verr("lat must be between -90 and 90")
	}
	if !within(in.Lon, 180) {
		return r, verr("lon must be between -180 and 180")
	}
	if in.AccuracyM != nil && (*in.AccuracyM < 0 || !within(*in.AccuracyM, MaxMeters)) {
		return r, verr("accuracy_m must be between 0 and %d", MaxMeters)
	}
	if in.AltitudeM != nil && !within(*in.AltitudeM, MaxMeters) {
		return r, verr("altitude_m must be between -%d and %d", MaxMeters, MaxMeters)
	}
	if in.SpeedMps != nil && (*in.SpeedMps < 0 || !within(*in.SpeedMps, MaxMPS)) {
		return r, verr("speed_mps must be between 0 and %d", MaxMPS)
	}
	if in.HeadingDeg != nil && (*in.HeadingDeg < 0 || !within(*in.HeadingDeg, 360)) {
		return r, verr("heading_deg must be between 0 and 360")
	}
	if in.BatteryPct != nil && (*in.BatteryPct < 0 || *in.BatteryPct > 100) {
		return r, verr("battery_pct must be between 0 and 100")
	}
	meta, err := CleanMetadata(in.Metadata)
	if err != nil {
		return r, err
	}
	r.metadata = meta
	return r, nil
}

// InsertFixes records fixes for an entity in one transaction, each stamped
// with the server's receive time (the same for all of them), and returns the
// number accepted and the entity's latest fix afterwards. Every fix is
// validated first; if any is invalid nothing is inserted. The batch is
// limited to MaxBatch.
func (s *Store) InsertFixes(ctx context.Context, entityID string, fixes []NewFix) (int, *Fix, error) {
	if len(fixes) == 0 {
		return 0, nil, verr("at least one fix is required")
	}
	if len(fixes) > MaxBatch {
		return 0, nil, verr("at most %d fixes per batch", MaxBatch)
	}
	rows := make([]fixRow, len(fixes))
	for i := range fixes {
		r, err := fixes[i].validate()
		if err != nil {
			return 0, nil, verr("fix %d: %v", i, err)
		}
		rows[i] = r
	}
	var latest *Fix
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// The lock keeps the entity from being deleted under the batch.
		row, err := rowID(ctx, tx, entityID, "FOR KEY SHARE")
		if err != nil {
			return err
		}
		// One round trip for the whole batch; the fixes get their ids in
		// this order.
		batch := &pgx.Batch{}
		for _, r := range rows {
			batch.Queue(`INSERT INTO Fixes (Entity_ID, Device_UTC, Latitude, Longitude,
				Accuracy_Meters, Altitude_Meters, Speed_MPS, Heading_Degrees, Battery_Percent, Metadata)
				VALUES ($1, $2::timestamp, $3::float8, $4::float8, $5::float8, $6::float8, $7::float8, $8::float8, $9::int, $10::jsonb)`,
				row, r.deviceTime, r.Lat, r.Lon, r.AccuracyM, r.AltitudeM, r.SpeedMps, r.HeadingDeg, r.BatteryPct, r.metadata)
		}
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
		latest, err = latestFix(ctx, tx, row, entityID)
		return err
	})
	if err != nil {
		return 0, nil, refused(err)
	}
	return len(rows), latest, nil
}

// FixQuery selects a slice of an entity's history. From is inclusive and To
// exclusive on received_at; the zero time means unbounded. Limit 0 means
// DefaultLimit.
type FixQuery struct {
	From  time.Time
	To    time.Time
	Limit int
}

// ListFixes returns the entity's fixes matching q, oldest first (received_at
// then id).
func (s *Store) ListFixes(ctx context.Context, entityID string, q FixQuery) ([]Fix, error) {
	if q.Limit == 0 {
		q.Limit = DefaultLimit
	}
	if q.Limit < 1 || q.Limit > MaxLimit {
		return nil, verr("limit must be between 1 and %d", MaxLimit)
	}
	row, err := rowID(ctx, s.Pool, entityID, "")
	if err != nil {
		return nil, err
	}
	query := `SELECT ` + fixCols + ` FROM Fixes f WHERE f.Entity_ID = $1`
	args := []any{row}
	if !q.From.IsZero() {
		args = append(args, q.From.UTC())
		query += fmt.Sprintf(` AND f.Received_UTC >= $%d::timestamp`, len(args))
	}
	if !q.To.IsZero() {
		args = append(args, q.To.UTC())
		query += fmt.Sprintf(` AND f.Received_UTC < $%d::timestamp`, len(args))
	}
	args = append(args, q.Limit)
	query += fmt.Sprintf(` ORDER BY f.Received_UTC, f.ID LIMIT $%d`, len(args))
	rows, err := s.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Fix{}
	for rows.Next() {
		f, err := scanFix(rows)
		if err != nil {
			return nil, err
		}
		f.EntityID = entityID
		out = append(out, *f)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- deleting

// MaxDeleteIDs is the most fix ids one FixSelector may name.
const MaxDeleteIDs = 100000

// FixSelector says which fixes a count or a delete is about. The conditions
// that are set must all hold:
//
//   - EntityID: the fixes of this entity ("" = of any entity);
//   - IDs: these fixes, by id;
//   - From (inclusive) and To (exclusive): received in this range, as in
//     FixQuery; the zero time is unbounded.
//
// A selector that names no IDs and no bound selects nothing unless All is
// set: "every fix of the entity" (or, without an EntityID, every fix there
// is) has to be asked for in so many words.
type FixSelector struct {
	EntityID string
	IDs      []int64
	From     time.Time
	To       time.Time
	All      bool
}

func (sel FixSelector) validate() error {
	if len(sel.IDs) > MaxDeleteIDs {
		return verr("at most %d ids per request", MaxDeleteIDs)
	}
	if !sel.From.IsZero() && !sel.To.IsZero() && !sel.From.Before(sel.To) {
		return verr("from must be before to")
	}
	if len(sel.IDs) == 0 && sel.From.IsZero() && sel.To.IsZero() && !sel.All {
		return verr("nothing selected: give ids, from and/or to, or all")
	}
	return nil
}

// run counts the selected fixes inside tx, or with del deletes them, and
// returns how many that was. An EntityID that names no entity is
// ErrNotFound.
func (sel FixSelector) run(ctx context.Context, tx pgx.Tx, del bool) (int64, error) {
	cond := []string{"true"}
	var args []any
	add := func(sql string, arg any) {
		args = append(args, arg)
		cond = append(cond, fmt.Sprintf(sql, len(args)))
	}
	if sel.EntityID != "" {
		row, err := rowID(ctx, tx, sel.EntityID, "")
		if err != nil {
			return 0, err
		}
		add("Entity_ID = $%d", row)
	}
	if len(sel.IDs) > 0 {
		add("ID = ANY($%d::bigint[])", sel.IDs) // an id given twice is one fix
	}
	if !sel.From.IsZero() {
		add("Received_UTC >= $%d::timestamp", sel.From.UTC())
	}
	if !sel.To.IsZero() {
		add("Received_UTC < $%d::timestamp", sel.To.UTC())
	}
	where := strings.Join(cond, " AND ")
	if del {
		tag, err := tx.Exec(ctx, `DELETE FROM Fixes WHERE `+where, args...)
		return tag.RowsAffected(), err
	}
	var n int64
	err := tx.QueryRow(ctx, `SELECT count(*) FROM Fixes WHERE `+where, args...).Scan(&n)
	return n, err
}

// CountFixes returns how many fixes sel selects: what DeleteFixes would
// delete.
func (s *Store) CountFixes(ctx context.Context, sel FixSelector) (int64, error) {
	return s.selected(ctx, sel, false)
}

// DeleteFixes deletes the fixes sel selects, in one transaction, and returns
// how many that was. The entities stay, also one left without any fix. An
// EntityID that names no entity is ErrNotFound; an id that names no fix (or
// a fix of another entity than EntityID) is passed over.
func (s *Store) DeleteFixes(ctx context.Context, sel FixSelector) (int64, error) {
	return s.selected(ctx, sel, true)
}

func (s *Store) selected(ctx context.Context, sel FixSelector, del bool) (int64, error) {
	if err := sel.validate(); err != nil {
		return 0, err
	}
	var n int64
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) (err error) {
		n, err = sel.run(ctx, tx, del)
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// DeleteEntity deletes the entity and every fix of it, and returns how many
// fixes that was. A phone whose entity is deleted makes it again, without
// its history, the next time it reports (the app re-creates an entity the
// server no longer knows).
func (s *Store) DeleteEntity(ctx context.Context, id string) (int64, error) {
	var n int64
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// Waits for a batch of fixes that is arriving; one that comes after
		// finds no entity.
		row, err := rowID(ctx, tx, id, "FOR UPDATE")
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM Fixes WHERE Entity_ID = $1`, row)
		if err != nil {
			return err
		}
		n = tag.RowsAffected()
		_, err = tx.Exec(ctx, `DELETE FROM Entities WHERE ID = $1`, row)
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// ---------------------------------------------------------------- statistics

// EntityStats is how much history an entity has. First and Last are the
// receive times of its oldest and newest fix (nil without any).
type EntityStats struct {
	ID    string  `json:"id"`
	Fixes int64   `json:"fixes"`
	First *string `json:"first_received_at"`
	Last  *string `json:"last_received_at"`
}

// Stats returns the fix count and time span of every entity, in the order of
// ListEntities.
func (s *Store) Stats(ctx context.Context) ([]EntityStats, error) {
	rows, err := s.Pool.Query(ctx, `SELECT e.Key, count(f.ID), min(f.Received_UTC), max(f.Received_UTC)
		FROM Entities e LEFT JOIN Fixes f ON f.Entity_ID = e.ID
		GROUP BY e.ID ORDER BY lower(e.Name), e.Key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EntityStats{}
	for rows.Next() {
		var st EntityStats
		var first, last *time.Time
		if err := rows.Scan(&st.ID, &st.Fixes, &first, &last); err != nil {
			return nil, err
		}
		st.First, st.Last = stampPtr(first), stampPtr(last)
		out = append(out, st)
	}
	return out, rows.Err()
}
