//go:build integration

package store

import (
	"encoding/json"
	"testing"
	"time"

	"household/internal/value"
)

// completeLegacyChore inserts a legacy repeating chore due at due, completes it
// through the store and returns its successor's due instant and key.
func completeLegacyChore(t *testing.T, f *recipeExpansionFixture, due time.Time, zone string, days int) (time.Time, string) {
	t.Helper()
	tid, oid := value.UUID(), value.UUID()
	tx, err := f.owner.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rollback(tx)
	if _, err = tx.Exec(f.ctx, `INSERT INTO chores.task_templates(id,household_id,title,repeat_days,timezone,created_by)
 VALUES($1,$2,'SYNTHETIC legacy repeating chore',$3,$4,$5)`, tid, f.identity.HouseholdID, days, zone, f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(f.ctx, `INSERT INTO chores.task_occurrences(id,household_id,template_id,occurrence_key,due_at,created_by)
 VALUES($1,$2,$3,'SYNTHETIC legacy key',$4,$5)`, oid, f.identity.HouseholdID, tid, due, f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	m, ok := f.store.Module("chores")
	if !ok {
		t.Fatal("chores module is not registered")
	}
	e, ok := m.Entity("task_occurrences")
	if !ok {
		t.Fatal("chores occurrences entity is not registered")
	}
	var version, generation int64
	if err = f.owner.QueryRow(f.ctx, `SELECT o.version,s.data_generation FROM chores.task_occurrences o
 JOIN core.module_states s ON s.household_id=o.household_id AND s.module_id='chores' WHERE o.id=$1`, oid).Scan(&version, &generation); err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Action(f.ctx, f.identity, m, e, oid, "complete", value.UUID(), value.UUID(),
		Mutation{Data: map[string]json.RawMessage{}, Version: version, Generation: generation}); err != nil {
		t.Fatal("complete legacy chore", err)
	}
	var next time.Time
	var key string
	if err = f.owner.QueryRow(f.ctx, `SELECT due_at,occurrence_key FROM chores.task_occurrences WHERE template_id=$1 AND id<>$2`, tid, oid).Scan(&next, &key); err != nil {
		t.Fatal("legacy successor", err)
	}
	return next, key
}

// TestChoreLegacySuccessorKeepsTheEarlierFoldInstant completes a legacy daily
// chore due the day before the autumn clock change. Its successor's wall time
// 02:30 occurs twice; the chores workspace resolves it to the earlier instant,
// and the legacy completion must do the same.
func TestChoreLegacySuccessorKeepsTheEarlierFoldInstant(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	due := time.Date(2026, 10, 24, 0, 30, 0, 0, time.UTC) // 02:30 summer time in Berlin
	next, key := completeLegacyChore(t, f, due, "Europe/Berlin", 1)
	if want := time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC); !next.Equal(want) {
		t.Errorf("legacy successor due %s, want the earlier 02:30 (%s) like the workspace", next.UTC().Format(time.RFC3339), want.Format(time.RFC3339))
	}
	if key != "2026-10-25 02:30:00" {
		t.Errorf("legacy successor key %q changed", key)
	}
}

// TestChoreLegacySuccessorPassesTheInputYearRange completes legacy chores whose
// computed successor falls after 2200. The workspace refuses such dates as
// input, but nothing entered them: completing the chore must create the
// successor with the same fold policy instead of failing the completion.
func TestChoreLegacySuccessorPassesTheInputYearRange(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	for _, tc := range []struct {
		name string
		due  time.Time
		days int
		want time.Time
		key  string
	}{
		{"new year after 2200", time.Date(2200, 12, 31, 8, 0, 0, 0, time.UTC), 1,
			time.Date(2201, 1, 1, 8, 0, 0, 0, time.UTC), "2201-01-01 09:00:00"},
		{"autumn fold after 2200 takes the earlier instant", time.Date(2201, 10, 24, 0, 30, 0, 0, time.UTC), 1,
			time.Date(2201, 10, 25, 0, 30, 0, 0, time.UTC), "2201-10-25 02:30:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next, key := completeLegacyChore(t, f, tc.due, "Europe/Berlin", tc.days)
			if !next.Equal(tc.want) {
				t.Errorf("legacy successor due %s, want %s", next.UTC().Format(time.RFC3339), tc.want.Format(time.RFC3339))
			}
			if key != tc.key {
				t.Errorf("legacy successor key %q, want %q", key, tc.key)
			}
		})
	}
}
