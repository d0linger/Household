//go:build integration

package store

import (
	"encoding/json"
	"testing"
	"time"

	"household/internal/value"
)

// TestChoreLegacySuccessorKeepsTheEarlierFoldInstant completes a legacy daily
// chore due the day before the autumn clock change. Its successor's wall time
// 02:30 occurs twice; the chores workspace resolves it to the earlier instant,
// and the legacy completion must do the same.
func TestChoreLegacySuccessorKeepsTheEarlierFoldInstant(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	tid, oid := value.UUID(), value.UUID()
	due := time.Date(2026, 10, 24, 0, 30, 0, 0, time.UTC) // 02:30 summer time in Berlin
	tx, err := f.owner.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rollback(tx)
	if _, err = tx.Exec(f.ctx, `INSERT INTO chores.task_templates(id,household_id,title,repeat_days,timezone,created_by)
 VALUES($1,$2,'SYNTHETIC legacy daily chore',1,'Europe/Berlin',$3)`, tid, f.identity.HouseholdID, f.identity.UserID); err != nil {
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
	if want := time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC); !next.Equal(want) {
		t.Errorf("legacy successor due %s, want the earlier 02:30 (%s) like the workspace", next.UTC().Format(time.RFC3339), want.Format(time.RFC3339))
	}
	if key != "2026-10-25 02:30:00" {
		t.Errorf("legacy successor key %q changed", key)
	}
}
