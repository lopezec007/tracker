package store

import (
	"errors"
	"testing"
	"time"
)

// history gives entity id three batches of two fixes at distinct receive
// times and returns those times; the fixes' latitudes are 0, 0, 1, 1, 2, 2.
func history(t *testing.T, s *Store, id string) []time.Time {
	t.Helper()
	var times []time.Time
	// After whatever the schema already holds: the entities of a test get
	// their histories one after the other.
	var start time.Time
	if err := s.Pool.QueryRow(ctx, `SELECT COALESCE(max(Received_UTC) + interval '1 minute', $1::timestamp) FROM Fixes`, base).Scan(&start); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		at := start.Add(time.Duration(i) * time.Minute)
		batch(t, s, id, at, NewFix{Lat: float64(i), Lon: 0}, NewFix{Lat: float64(i), Lon: 1})
		times = append(times, at)
	}
	return times
}

func ids(t *testing.T, s *Store, entity string) []int64 {
	t.Helper()
	fixes, err := s.ListFixes(ctx, entity, FixQuery{})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]int64, len(fixes))
	for i, f := range fixes {
		out[i] = f.ID
	}
	return out
}

func TestDeleteFixesByID(t *testing.T) {
	s := openTest(t)
	mustEntity(t, s, "p", "P", "")
	mustEntity(t, s, "q", "Q", "")
	history(t, s, "p")
	history(t, s, "q")
	p, q := ids(t, s, "p"), ids(t, s, "q")

	// The count says what a delete would do, and deletes nothing.
	sel := FixSelector{EntityID: "p", IDs: []int64{p[0], p[3], p[3], q[0], 99999}}
	if n, err := s.CountFixes(ctx, sel); err != nil || n != 2 {
		t.Fatalf("count: %d %v", n, err)
	}
	if got := ids(t, s, "p"); len(got) != 6 {
		t.Fatalf("count deleted something: %v", got)
	}
	// Twice the same id is one fix; another entity's fix and an unknown id are passed over.
	if n, err := s.DeleteFixes(ctx, sel); err != nil || n != 2 {
		t.Fatalf("delete: %d %v", n, err)
	}
	if got := ids(t, s, "p"); len(got) != 4 || got[0] != p[1] || got[2] != p[4] {
		t.Fatalf("p after: %v", got)
	}
	if got := ids(t, s, "q"); len(got) != 6 {
		t.Fatalf("q was touched: %v", got)
	}
	// Without an entity the ids are anyone's.
	if n, err := s.DeleteFixes(ctx, FixSelector{IDs: []int64{p[1], q[0]}}); err != nil || n != 2 {
		t.Fatalf("delete across entities: %d %v", n, err)
	}
	// A great many ids, most of them no fix's.
	many := make([]int64, 0, 50000)
	for i := 0; i < 49999; i++ {
		many = append(many, int64(100000+i))
	}
	many = append(many, q[5])
	if n, err := s.DeleteFixes(ctx, FixSelector{EntityID: "q", IDs: many}); err != nil || n != 1 {
		t.Fatalf("delete with many ids: %d %v", n, err)
	}
	if got := ids(t, s, "q"); len(got) != 4 {
		t.Fatalf("q after: %v", got)
	}
}

func TestDeleteFixesByRange(t *testing.T) {
	s := openTest(t)
	mustEntity(t, s, "p", "P", "")
	mustEntity(t, s, "q", "Q", "")
	tp := history(t, s, "p")
	tq := history(t, s, "q")

	// from is inclusive and to exclusive, as in ListFixes: exactly the middle batch.
	if n, err := s.DeleteFixes(ctx, FixSelector{EntityID: "p", From: tp[1], To: tp[2]}); err != nil || n != 2 {
		t.Fatalf("range: %d %v", n, err)
	}
	left, _ := s.ListFixes(ctx, "p", FixQuery{})
	if len(left) != 4 || left[1].Lat != 0 || left[2].Lat != 2 {
		t.Fatalf("p after range: %+v", left)
	}
	// Ids and a range together: both must hold.
	q := ids(t, s, "q")
	if n, err := s.DeleteFixes(ctx, FixSelector{EntityID: "q", IDs: []int64{q[0], q[2]}, From: tq[1]}); err != nil || n != 1 {
		t.Fatalf("ids and range: %d %v", n, err)
	}
	// Without an entity a range is every entity's: everything received before q's last batch.
	if n, err := s.DeleteFixes(ctx, FixSelector{To: tq[2]}); err != nil || n != 4+3 {
		t.Fatalf("every entity before: %d %v", n, err)
	}
	if got := ids(t, s, "p"); len(got) != 0 {
		t.Fatalf("p after: %v", got)
	}
	if got := ids(t, s, "q"); len(got) != 2 {
		t.Fatalf("q after: %v", got)
	}
	// The entity that lost everything is still there, with no latest fix.
	e, err := s.GetEntity(ctx, "p")
	if err != nil || e.Latest != nil {
		t.Fatalf("p: %+v %v", e, err)
	}
	// And takes fixes again.
	mustInsert(t, s, "p", NewFix{Lat: 9, Lon: 9})
}

func TestDeleteFixesLatestMoves(t *testing.T) {
	s := openTest(t)
	mustEntity(t, s, "p", "P", "")
	history(t, s, "p")
	p := ids(t, s, "p")
	if n, err := s.DeleteFixes(ctx, FixSelector{EntityID: "p", IDs: p[4:]}); err != nil || n != 2 {
		t.Fatalf("delete: %d %v", n, err)
	}
	e, err := s.GetEntity(ctx, "p")
	if err != nil || e.Latest == nil || e.Latest.ID != p[3] {
		t.Fatalf("latest after deleting the newest: %+v %v", e.Latest, err)
	}
	all, err := s.ListEntities(ctx)
	if err != nil || len(all) != 1 || all[0].Latest == nil || all[0].Latest.ID != p[3] {
		t.Fatalf("list after deleting the newest: %+v %v", all, err)
	}
}

func TestDeleteFixesSelectorRules(t *testing.T) {
	s := openTest(t)
	mustEntity(t, s, "p", "P", "")
	tp := history(t, s, "p")

	// Nothing selected is not "everything".
	for name, sel := range map[string]FixSelector{
		"empty":       {},
		"entity only": {EntityID: "p"},
		"backwards":   {EntityID: "p", From: tp[2], To: tp[0]},
		"empty range": {EntityID: "p", From: tp[1], To: tp[1]},
		"too many":    {IDs: make([]int64, MaxDeleteIDs+1)},
	} {
		if _, err := s.DeleteFixes(ctx, sel); !isValidation(err) {
			t.Errorf("%s: delete: %v", name, err)
		}
		if _, err := s.CountFixes(ctx, sel); !isValidation(err) {
			t.Errorf("%s: count: %v", name, err)
		}
	}
	if got := ids(t, s, "p"); len(got) != 6 {
		t.Fatalf("a refused delete deleted: %v", got)
	}
	// An entity that does not exist is not "no fixes".
	if _, err := s.DeleteFixes(ctx, FixSelector{EntityID: "nobody", All: true}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown entity: %v", err)
	}
	if _, err := s.CountFixes(ctx, FixSelector{EntityID: "nobody", All: true}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown entity, count: %v", err)
	}
	// All, said in so many words.
	if n, err := s.CountFixes(ctx, FixSelector{EntityID: "p", All: true}); err != nil || n != 6 {
		t.Fatalf("count all: %d %v", n, err)
	}
	if n, err := s.DeleteFixes(ctx, FixSelector{EntityID: "p", All: true}); err != nil || n != 6 {
		t.Fatalf("delete all: %d %v", n, err)
	}
	if n, err := s.DeleteFixes(ctx, FixSelector{EntityID: "p", All: true}); err != nil || n != 0 {
		t.Fatalf("delete all again: %d %v", n, err)
	}
}

func TestDeleteEntity(t *testing.T) {
	s := openTest(t)
	mustEntity(t, s, "p", "P", "")
	mustEntity(t, s, "q", "Q", "")
	history(t, s, "p")
	history(t, s, "q")

	if n, err := s.DeleteEntity(ctx, "p"); err != nil || n != 6 {
		t.Fatalf("delete: %d %v", n, err)
	}
	if _, err := s.GetEntity(ctx, "p"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("p is still there: %v", err)
	}
	if _, err := s.ListFixes(ctx, "p", FixQuery{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("p's fixes: %v", err)
	}
	if got := ids(t, s, "q"); len(got) != 6 {
		t.Fatalf("q was touched: %v", got)
	}
	for _, id := range []string{"p", "nobody", ""} {
		if _, err := s.DeleteEntity(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("delete %q again: %v", id, err)
		}
	}
	// What a phone does when the server no longer knows it: the entity is
	// made again, under the same id, with no history.
	mustEntity(t, s, "p", "P", "")
	mustInsert(t, s, "p", NewFix{Lat: 1, Lon: 1})
	if got := ids(t, s, "p"); len(got) != 1 {
		t.Fatalf("p after coming back: %v", got)
	}
	// An entity without fixes goes too.
	mustEntity(t, s, "r", "R", "")
	if n, err := s.DeleteEntity(ctx, "r"); err != nil || n != 0 {
		t.Fatalf("delete an empty entity: %d %v", n, err)
	}
}

func TestStats(t *testing.T) {
	s := openTest(t)
	if st, err := s.Stats(ctx); err != nil || len(st) != 0 {
		t.Fatalf("empty: %+v %v", st, err)
	}
	mustEntity(t, s, "b", "Bea", "")
	mustEntity(t, s, "a", "al", "")
	mustEntity(t, s, "c", "Cy", "")
	tb := history(t, s, "b")
	mustInsert(t, s, "c", NewFix{Lat: 1, Lon: 1})
	st, err := s.Stats(ctx)
	if err != nil || len(st) != 3 {
		t.Fatalf("stats: %+v %v", st, err)
	}
	// In ListEntities' order: by name, whatever its case.
	if st[0].ID != "a" || st[1].ID != "b" || st[2].ID != "c" {
		t.Fatalf("order: %+v", st)
	}
	if st[0].Fixes != 0 || st[0].First != nil || st[0].Last != nil {
		t.Fatalf("an entity without fixes: %+v", st[0])
	}
	if st[1].Fixes != 6 || st[1].First == nil || st[1].Last == nil {
		t.Fatalf("b: %+v", st[1])
	}
	first, _ := time.Parse(time.RFC3339Nano, *st[1].First)
	last, _ := time.Parse(time.RFC3339Nano, *st[1].Last)
	if !first.Equal(tb[0]) || !last.Equal(tb[2]) {
		t.Fatalf("b's span: %v to %v, want %v to %v", first, last, tb[0], tb[2])
	}
	if st[2].Fixes != 1 || *st[2].First != *st[2].Last {
		t.Fatalf("c: %+v", st[2])
	}
}
