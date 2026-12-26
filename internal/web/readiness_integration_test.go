//go:build integration

package web

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// slowContracts counts the contract inspectors a pool runs and delays each by
// delay when set.
type slowContracts struct {
	delay   atomic.Int64
	queries atomic.Int64
}

func (s *slowContracts) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "_ready()") {
		s.queries.Add(1)
		if delay := time.Duration(s.delay.Load()); delay > 0 {
			select {
			case <-time.After(delay):
			case <-ctx.Done():
			}
		}
	}
	return ctx
}

func (s *slowContracts) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestReadinessProbeAnswersWithoutWaitingForTheContractInspection(t *testing.T) {
	f := newIntegrationFixture(t)
	config, err := pgxpool.ParseConfig(os.Getenv("HOUSEHOLD_TEST_APP_URL"))
	if err != nil {
		t.Fatal("invalid isolated App fixture configuration")
	}
	trace := &slowContracts{}
	config.ConnConfig.Tracer = trace
	config.ConnConfig.RuntimeParams["statement_timeout"] = "10000"
	pool, err := pgxpool.NewWithConfig(f.ctx, config)
	if err != nil {
		t.Fatal("open isolated instrumented App pool")
	}
	defer pool.Close()
	logs := &lockedBuffer{}
	s := &Server{Pool: pool, Log: slog.New(slog.NewTextHandler(logs, nil))}
	probe := func() (int, time.Duration) {
		recorder := httptest.NewRecorder()
		started := time.Now()
		s.ready(recorder, httptest.NewRequestWithContext(f.ctx, http.MethodGet, "/health/ready", nil))
		return recorder.Code, time.Since(started)
	}
	if code, took := probe(); code != http.StatusServiceUnavailable || took > time.Second || trace.queries.Load() != 0 {
		t.Fatal("before the first inspection a probe must answer unavailable at once without inspecting", code, took, trace.queries.Load())
	}

	watch, cancel := context.WithCancel(f.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.WatchReadiness(watch)
	}()
	stop := func() {
		cancel()
		<-done
	}
	defer stop()
	started := time.Now()
	for {
		code, took := probe()
		if took > time.Second {
			t.Fatal("a probe waited for the background inspection", took)
		}
		if code == http.StatusOK {
			break
		}
		if time.Since(started) > 2*time.Minute {
			t.Fatalf("not ready after the first background inspection: %s", logs.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
	if trace.queries.Load() < 20 || !strings.Contains(logs.String(), "readiness: contract inspection passed") {
		t.Fatalf("readiness did not come from a completed contract inspection (%d inspectors): %s", trace.queries.Load(), logs.String())
	}
	t.Logf("ready %v after the watcher started", time.Since(started))

	// Contract inspectors that take three seconds each do not slow a probe:
	// it runs only the schema check.
	trace.delay.Store(int64(3 * time.Second))
	s.readiness.checked = time.Time{}
	inspected := trace.queries.Load()
	if code, took := probe(); code != http.StatusOK || took > time.Second || trace.queries.Load() != inspected {
		t.Fatal("a probe ran or waited for contract inspectors", code, took, trace.queries.Load()-inspected)
	}

	// A broken contract withdraws readiness once an inspection completed,
	// although the schema check still passes; the repair restores it.
	stop()
	trace.delay.Store(0)
	if _, err = f.owner.Exec(f.ctx, "GRANT TRUNCATE ON pantry.stock_batch_lines TO household_app"); err != nil {
		t.Fatal("break the stock batch contract", err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, err := f.owner.Exec(cleanup, "REVOKE TRUNCATE ON pantry.stock_batch_lines FROM household_app"); err != nil {
			t.Errorf("repair the stock batch contract: %v", err)
		}
	}()
	if err = s.checkSchemas(f.ctx); err != nil {
		t.Fatal("the schema check must not depend on module contracts", err)
	}
	s.inspectContractsOnce(f.ctx, contractRetry)
	if code, _ := probe(); code != http.StatusServiceUnavailable {
		t.Fatal("a failed contract inspection must withdraw readiness", code)
	}
	if !strings.Contains(logs.String(), "readiness: contract inspection failed") || !strings.Contains(logs.String(), "error=\"incomplete ") {
		t.Fatalf("the failed inspection was not logged with its reason: %s", logs.String())
	}
	if _, err = f.owner.Exec(f.ctx, "REVOKE TRUNCATE ON pantry.stock_batch_lines FROM household_app"); err != nil {
		t.Fatal("repair the stock batch contract", err)
	}
	s.inspectContractsOnce(f.ctx, contractRetry)
	if code, _ := probe(); code != http.StatusOK {
		t.Fatal("a passed inspection after the repair must restore readiness", code)
	}
}
