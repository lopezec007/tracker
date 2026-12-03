package db_test

import (
	"context"
	"testing"

	"tracker/internal/db"
	"tracker/internal/testdb"
)

// The migrations make the tracker's tables in the tracker's own schema, the
// first of the search path, and record themselves there; a second run has
// nothing to do.
func TestMigrate(t *testing.T) {
	ctx := context.Background()
	pool := testdb.EmptyPool(t)
	applied, err := db.Migrate(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != 2 || applied[0] != "0001_schema.sql" || applied[1] != "0002_seed.sql" {
		t.Fatalf("applied: %v", applied)
	}
	for _, table := range []string{"entities", "fixes", "settings", "schema_migrations"} {
		var schema, first string
		if err := pool.QueryRow(ctx, `SELECT n.nspname, current_schema() FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE c.oid = to_regclass($1)`, table).Scan(&schema, &first); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if schema != first {
			t.Errorf("%s is in schema %s, not the tracker's (%s)", table, schema, first)
		}
	}
	// Core's own Schema_Migrations is another table, with Core's migrations.
	var own, all int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM Schema_Migrations),
		(SELECT count(*) FROM pg_class WHERE relname = 'schema_migrations' AND relnamespace IN (
			SELECT oid FROM pg_namespace WHERE nspname = ANY (current_schemas(false))))`).Scan(&own, &all); err != nil {
		t.Fatal(err)
	}
	if own != 2 || all != 2 {
		t.Errorf("the tracker's Schema_Migrations has %d rows; the search path has %d such tables", own, all)
	}
	if again, err := db.Migrate(ctx, pool); err != nil || len(again) != 0 {
		t.Fatalf("a second run: %v %v", again, err)
	}
	if db.SearchPath("tracker") != "tracker, core" {
		t.Errorf("search path: %q", db.SearchPath("tracker"))
	}
}
