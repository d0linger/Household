//go:build integration

package web

import (
	"io"
	"log/slog"
	"testing"

	"household/internal/worker"
)

// The worker takes part in the live restore drain one unit at a time: one
// tick step or one claimed job. A pause that starts mid-tick therefore stops
// further work at the next unit instead of after the whole tick.
func TestWorkerAdmissionCoversOneStepOrJobAtATime(t *testing.T) {
	f := newIntegrationFixture(t)
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	claimed := func(pattern string) int {
		t.Helper()
		var n int
		if err := f.owner.QueryRow(f.ctx, "SELECT count(*) FROM core.jobs WHERE kind='housekeeping' AND attempts>0 AND dedupe_key LIKE $1", pattern).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Phase 1: the pause begins once the database check and the first step
	// were admitted. Errorf keeps phase 2 running when this phase fails.
	var calls, held int
	background := &worker.Worker{Pool: f.pool, Log: discard, Cfg: f.app.Cfg, Admit: func() (func(), bool) {
		calls++
		if calls > 2 {
			return nil, false
		}
		held++
		return func() { held-- }, true
	}}
	t.Cleanup(func() { _ = background.Close() })
	if err := background.Tick(f.ctx); err != nil {
		t.Errorf("paused tick: %v", err)
	}
	if calls != 3 || held != 0 {
		t.Errorf("paused tick asked for %d admissions (%d still held), want the database check, one step and one refusal", calls, held)
	}
	if n := claimed("housekeeping/%"); n != 0 {
		t.Errorf("paused tick claimed %d jobs", n)
	}

	// Phase 2: three due jobs; the pause begins as soon as one was claimed.
	if _, err := f.owner.Exec(f.ctx, "DELETE FROM core.jobs WHERE kind='housekeeping'"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.jobs(household_id,kind,dedupe_key,available_at)
 SELECT $1,'housekeeping','housekeeping/admission-'||n,now()-interval '1 minute' FROM generate_series(1,3) n`, f.identity.HouseholdID); err != nil {
		t.Fatal(err)
	}
	calls, held = 0, 0
	background.Admit = func() (func(), bool) {
		calls++
		if claimed("housekeeping/admission-%") > 0 {
			return nil, false
		}
		held++
		return func() { held-- }, true
	}
	if err := background.Tick(f.ctx); err != nil {
		t.Fatalf("tick with due jobs: %v", err)
	}
	if n := claimed("housekeeping/admission-%"); n != 1 || held != 0 {
		t.Fatalf("a pause during the job loop let the tick claim %d of 3 jobs (%d admissions held), want 1", n, held)
	}
}
