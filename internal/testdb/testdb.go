// Package testdb gives tests a migrated, empty tracker database.
//
// Tests need a PostgreSQL server: set TRACKER_TEST_DATABASE_URL to a
// database the tests may create schemas in (they skip when it is unset), e.g.
//
//	TRACKER_TEST_DATABASE_URL=postgres:///tracker_test?host=/var/run/postgresql go test ./...
//
// Every call to New works in its own throwaway pair of schemas, dropped when
// the test ends, so tests can run in parallel against one database: one
// holds the tracker's tables and the other the portal's Core schema (Users),
// with the search path the tracker has in production under other names
// (Burrow's testdb package sets them up).
package testdb

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	burrow "github.com/lopezec007/burrow/testdb"

	"tracker/internal/db"
	"tracker/internal/store"
)

// EnvVar names the environment variable holding the test database's URL.
const EnvVar = "TRACKER_TEST_DATABASE_URL"

// New returns a store over a fresh schema with all migrations applied.
func New(t testing.TB) *store.Store {
	t.Helper()
	return store.New(NewPool(t))
}

// EmptyPool is NewPool before the tracker's migrations: the Core schema is
// there, the tracker's own is empty (for tests of the migrations themselves).
func EmptyPool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	o := db.Options("")
	return burrow.New(t, burrow.Options{EnvVar: EnvVar, App: o.App, Loc: o.Loc, Params: o.Params})
}

// NewPool is New without the store wrapper.
func NewPool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	pool := EmptyPool(t)
	if _, err := db.Migrate(context.Background(), pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return pool
}

// AddUser adds a user to the Core schema (a person, as the portal would)
// and returns their id.
func AddUser(t testing.TB, pool *pgxpool.Pool, name string) int64 {
	t.Helper()
	return burrow.AddUser(t, pool, name)
}
