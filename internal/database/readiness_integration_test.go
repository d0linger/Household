//go:build integration

package database

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// readinessTrace records what a pool sends: single statements, batches, and
// how many contract inspectors ran at once.
type readinessTrace struct {
	mu                          sync.Mutex
	queries, batched            []string
	batches, running, inspected int
	most                        int
}

type readinessTraceKey struct{}

func (r *readinessTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queries = append(r.queries, data.SQL)
	if !strings.Contains(data.SQL, "_ready()") {
		return ctx
	}
	r.inspected++
	r.running++
	r.most = max(r.most, r.running)
	return context.WithValue(ctx, readinessTraceKey{}, true)
}

func (r *readinessTrace) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if inspector, _ := ctx.Value(readinessTraceKey{}).(bool); inspector {
		r.mu.Lock()
		r.running--
		r.mu.Unlock()
	}
}

func (r *readinessTrace) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	r.mu.Lock()
	r.batches++
	r.mu.Unlock()
	return ctx
}

func (r *readinessTrace) TraceBatchQuery(_ context.Context, _ *pgx.Conn, data pgx.TraceBatchQueryData) {
	r.mu.Lock()
	r.batched = append(r.batched, data.SQL)
	r.mu.Unlock()
}

func (r *readinessTrace) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}

func (r *readinessTrace) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queries, r.batched, r.batches, r.inspected, r.most = nil, nil, 0, 0, 0
}

// readinessDatabase migrates the isolated household_test database afresh,
// under the integration fixtures' advisory lock, and drops its schemas again
// at the end. It returns the owner pool and the owner/runtime URLs.
func readinessDatabase(t *testing.T) (ctx context.Context, owner *pgxpool.Pool, ownerURL, appURL string) {
	t.Helper()
	ownerURL, appURL = os.Getenv("HOUSEHOLD_TEST_OWNER_URL"), os.Getenv("HOUSEHOLD_TEST_APP_URL")
	if ownerURL == "" || appURL == "" {
		if os.Getenv("HOUSEHOLD_REQUIRE_INTEGRATION") == "1" {
			t.Fatal("isolated PostgreSQL owner and app URLs are required")
		}
		t.Skip("isolated PostgreSQL owner and app URLs are required")
	}
	ownerConfig, ownerErr := pgx.ParseConfig(ownerURL)
	appConfig, appErr := pgx.ParseConfig(appURL)
	if ownerErr != nil || appErr != nil {
		t.Fatal("invalid isolated PostgreSQL configuration")
	}
	if ownerConfig.Database != "household_test" || appConfig.Database != "household_test" ||
		ownerConfig.User != "household_owner" || appConfig.User != "household_app" ||
		ownerConfig.Host != appConfig.Host || ownerConfig.Port != appConfig.Port {
		t.Fatal("refusing readiness checks outside household_test with separate household_owner/household_app roles on one endpoint")
	}
	for _, fallback := range append(ownerConfig.Fallbacks, appConfig.Fallbacks...) {
		if fallback == nil || fallback.Host != ownerConfig.Host || fallback.Port != ownerConfig.Port {
			t.Fatal("refusing a fallback endpoint other than the isolated test server")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	t.Cleanup(cancel)
	owner, err := Open(ctx, ownerURL, 4)
	if err != nil {
		t.Fatal("open isolated owner pool")
	}
	t.Cleanup(owner.Close)
	var name, role string
	if err = owner.QueryRow(ctx, "SELECT current_database(),current_user").Scan(&name, &role); err != nil || name != "household_test" || role != "household_owner" {
		t.Fatal("refusing readiness setup outside the isolated household_test database")
	}
	lock, err := owner.Acquire(ctx)
	if err != nil {
		t.Fatal("acquire isolated owner connection")
	}
	var locked bool
	if err = lock.QueryRow(ctx, "SELECT pg_try_advisory_lock(726241999)").Scan(&locked); err != nil || !locked {
		lock.Release()
		t.Fatal("isolated database is already in use by another integration fixture")
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, err := lock.Exec(cleanup, "SELECT pg_advisory_unlock(726241999)"); err != nil {
			t.Errorf("release integration lock: %v", err)
		}
		lock.Release()
	})
	dropSchemas := func(ctx context.Context) error {
		tx, err := owner.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		for n := len(Schemas) - 1; n >= 0; n-- {
			if _, err = tx.Exec(ctx, "DROP SCHEMA IF EXISTS "+pgx.Identifier{Schemas[n]}.Sanitize()+" CASCADE"); err != nil {
				return err
			}
		}
		return tx.Commit(ctx)
	}
	t.Cleanup(func() {
		// Dropping every schema takes over thirty seconds on a loaded host.
		cleanup, stop := context.WithTimeout(context.Background(), 2*time.Minute)
		defer stop()
		if err := dropSchemas(cleanup); err != nil {
			t.Errorf("clean integration schemas: %v", err)
		}
	})
	if err = dropSchemas(ctx); err != nil {
		t.Fatal("reset integration schemas", err)
	}
	if err = Migrate(ctx, ownerURL); err != nil {
		t.Fatal("migrate integration schemas", err)
	}
	return ctx, owner, ownerURL, appURL
}

// tracedPool opens a runtime-role pool with Open's statement timeout whose
// statements trace records.
func tracedPool(ctx context.Context, t *testing.T, appURL string, conns int32, trace *readinessTrace) *pgxpool.Pool {
	t.Helper()
	config, err := pgxpool.ParseConfig(appURL)
	if err != nil {
		t.Fatal("invalid isolated app configuration")
	}
	config.MaxConns = conns
	config.ConnConfig.ConnectTimeout = 5 * time.Second
	config.ConnConfig.RuntimeParams["statement_timeout"] = "10000"
	config.ConnConfig.Tracer = trace
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal("open isolated app pool")
	}
	t.Cleanup(pool.Close)
	var name, role string
	if err = pool.QueryRow(ctx, "SELECT current_database(),current_user").Scan(&name, &role); err != nil || name != "household_test" || role != "household_app" {
		t.Fatal("refusing readiness checks outside the isolated household_test runtime role")
	}
	trace.reset()
	return pool
}

func TestReadinessSchemaCheckAndContractInspectionOnAMigratedDatabase(t *testing.T) {
	ctx, owner, _, appURL := readinessDatabase(t)
	trace := &readinessTrace{}
	app := tracedPool(ctx, t, appURL, 4, trace)
	check := func(t *testing.T, query string) readinessCheck {
		t.Helper()
		for _, check := range readinessChecks() {
			if check.query == query {
				return check
			}
		}
		t.Fatalf("no readiness check %q", query)
		return readinessCheck{}
	}
	// exec runs an owner statement and registers the statement that undoes it.
	exec := func(t *testing.T, change, undo string, args ...any) {
		t.Helper()
		if _, err := owner.Exec(ctx, change, args...); err != nil {
			t.Fatal("change isolated database", err)
		}
		t.Cleanup(func() {
			cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			if _, err := owner.Exec(cleanup, undo, args...); err != nil {
				t.Errorf("undo isolated database change: %v", err)
			}
		})
	}
	intact := func(t *testing.T) {
		t.Helper()
		if err := CheckSchemas(ctx, app); err != nil {
			t.Fatal("schema check failed on the intact database", err)
		}
		if err := InspectContracts(ctx, app); err != nil {
			t.Fatal("contract inspection failed on the intact database", err)
		}
	}

	t.Run("both checks pass and the schema check runs no inspector", func(t *testing.T) {
		trace.reset()
		started := time.Now()
		if err := CheckSchemas(ctx, app); err != nil {
			t.Fatal("schema check failed on a migrated database", err)
		}
		cheap := time.Since(started)
		trace.mu.Lock()
		batches, batched, queries := trace.batches, slices.Clone(trace.batched), slices.Clone(trace.queries)
		trace.mu.Unlock()
		if batches != 1 || len(queries) != 0 || len(batched) != len(Schemas)+1 || slices.ContainsFunc(batched, func(sql string) bool { return strings.Contains(sql, "_ready()") }) {
			t.Fatalf("the schema check must be one batch without contract inspectors: batches=%d queries=%v batched=%v", batches, queries, batched)
		}
		trace.reset()
		started = time.Now()
		if err := InspectContracts(ctx, app); err != nil {
			t.Fatal("contract inspection failed on a migrated database", err)
		}
		deep := time.Since(started)
		trace.mu.Lock()
		inspected, most := trace.inspected, trace.most
		trace.mu.Unlock()
		if inspected != len(readinessChecks()) || most != 1 {
			t.Fatalf("the background inspection must run every inspector on one lane: inspected=%d most=%d", inspected, most)
		}
		started = time.Now()
		if err := Ready(ctx, app); err != nil {
			t.Fatal("full readiness failed on a migrated database", err)
		}
		t.Logf("first schema check %v; contract inspection on one lane %v; full Ready on three lanes %v", cheap, deep, time.Since(started))
	})

	t.Run("the schema check stays far below the probe budget", func(t *testing.T) {
		durations := make([]time.Duration, 0, 30)
		for range cap(durations) {
			started := time.Now()
			if err := CheckSchemas(ctx, app); err != nil {
				t.Fatal("schema check failed", err)
			}
			durations = append(durations, time.Since(started))
		}
		slices.Sort(durations)
		p50, p90 := durations[len(durations)/2], durations[len(durations)*9/10]
		t.Logf("schema check n=%d min=%v p50=%v p90=%v max=%v", len(durations), durations[0], p50, p90, durations[len(durations)-1])
		// The probe gives the schema check two seconds; timing is reported,
		// and only the median is held to that budget on a loaded host.
		if p50 >= 2*time.Second {
			t.Fatal("the schema check exceeds the probe budget", p50)
		}
	})

	t.Run("a dirty ledger fails the schema check", func(t *testing.T) {
		exec(t, "UPDATE core.schema_migrations SET dirty=true", "UPDATE core.schema_migrations SET dirty=false")
		if err := CheckSchemas(ctx, app); err == nil || err.Error() != "incompatible schema core" {
			t.Fatal("a dirty ledger passed the schema check", err)
		}
	})

	t.Run("a mismatched version fails the schema check", func(t *testing.T) {
		exec(t, "UPDATE meters.schema_migrations SET version=version-1", "UPDATE meters.schema_migrations SET version=version+1")
		if err := CheckSchemas(ctx, app); err == nil || err.Error() != "incompatible schema meters" {
			t.Fatal("a mismatched version passed the schema check", err)
		}
	})

	t.Run("a writable ledger fails the schema check", func(t *testing.T) {
		intact(t)
		exec(t, "GRANT INSERT ON shopping.schema_migrations TO household_app", "REVOKE INSERT ON shopping.schema_migrations FROM household_app")
		if err := CheckSchemas(ctx, app); err == nil || err.Error() != "migration ledger is writable by the runtime role" {
			t.Fatal("a writable ledger passed the schema check", err)
		}
	})

	t.Run("a missing ledger fails the schema check", func(t *testing.T) {
		intact(t)
		exec(t, "ALTER TABLE mealplan.schema_migrations RENAME TO schema_migrations_hidden", "ALTER TABLE mealplan.schema_migrations_hidden RENAME TO schema_migrations")
		// pgx prepares a batch's new statements before it runs any, so a fresh
		// connection reports the missing relation at the first read; one that
		// prepared the check already reports it at the ledger's own read.
		// Either way the check fails and the PostgreSQL error names the relation.
		fresh := tracedPool(ctx, t, appURL, 1, &readinessTrace{})
		for _, pool := range []*pgxpool.Pool{app, fresh} {
			var pgErr *pgconn.PgError
			err := CheckSchemas(ctx, pool)
			if !errors.As(err, &pgErr) || pgErr.Code != "42P01" || !strings.Contains(err.Error(), `"mealplan.schema_migrations"`) {
				t.Fatal("a missing ledger passed the schema check or lost its relation", err)
			}
			t.Logf("missing ledger reported as %q", err)
		}
	})

	t.Run("the contract inspection still detects a broken contract", func(t *testing.T) {
		intact(t)
		// stock_batch_ready requires that the runtime role cannot truncate
		// stock batch lines; the schema check does not look at that.
		exec(t, "GRANT TRUNCATE ON pantry.stock_batch_lines TO household_app", "REVOKE TRUNCATE ON pantry.stock_batch_lines FROM household_app")
		if err := CheckSchemas(ctx, app); err != nil {
			t.Fatal("the schema check must not depend on module contracts", err)
		}
		stockBatch := check(t, "SELECT pantry.stock_batch_ready()")
		if err := inspectReadiness(ctx, poolRows(app), []readinessCheck{stockBatch}, 1); err == nil || err.Error() != stockBatch.incomplete {
			t.Fatal("the stock batch inspector missed the broken contract", err)
		}
		// Composite inspectors that include the stock batch contract may
		// report it first; any of them is a definite failure.
		failed := func(err error) bool {
			var pgErr *pgconn.PgError
			return err != nil && strings.HasPrefix(err.Error(), "incomplete ") && !errors.As(err, &pgErr) && !Interrupted(err)
		}
		err := InspectContracts(ctx, app)
		if !failed(err) {
			t.Fatal("the contract inspection missed the broken contract", err)
		}
		t.Logf("contract inspection reported %q", err)
		if err = Ready(ctx, app); !failed(err) {
			t.Fatal("full readiness missed the broken contract", err)
		}
	})

	t.Run("the contract inspection passes again after the repair", intact)

	t.Run("a statement timeout only interrupts the contract inspection", func(t *testing.T) {
		// One connection, so the session's one-millisecond statement timeout
		// applies to every inspector after the guard query.
		slow := tracedPool(ctx, t, appURL, 1, &readinessTrace{})
		if _, err := slow.Exec(ctx, "SET statement_timeout=1"); err != nil {
			t.Fatal("shorten the statement timeout", err)
		}
		err := InspectContracts(ctx, slow)
		var pgErr *pgconn.PgError
		if !Interrupted(err) || !errors.As(err, &pgErr) || pgErr.Code != "57014" {
			t.Fatal("a statement timeout must only interrupt the inspection", err)
		}
	})

	t.Run("a canceled caller interrupts the contract inspection", func(t *testing.T) {
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if err := InspectContracts(canceled, app); !errors.Is(err, context.Canceled) || !Interrupted(err) {
			t.Fatal("caller cancellation identity lost", err)
		}
		if app.Stat().AcquiredConns() != 0 {
			t.Fatal("a canceled inspection retained a pool connection")
		}
	})
}
