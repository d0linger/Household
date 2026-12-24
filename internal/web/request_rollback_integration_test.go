//go:build integration

package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"household/internal/audit"
	"household/internal/value"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// disconnectTracer cancels the request context when a matching statement
// starts, as a client disconnect would between two statements, and records
// how the transaction's rollback ended.
type disconnectTracer struct {
	mu         sync.Mutex
	match      string
	disconnect context.CancelFunc
	rollbacks  []error
}

type rollbackStatement struct{}

func (d *disconnectTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.match != "" && strings.Contains(data.SQL, d.match) {
		d.match = ""
		d.disconnect()
	}
	if strings.EqualFold(strings.TrimSpace(data.SQL), "rollback") {
		return context.WithValue(ctx, rollbackStatement{}, true)
	}
	return ctx
}

func (d *disconnectTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if ctx.Value(rollbackStatement{}) == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rollbacks = append(d.rollbacks, data.Err)
}

// A client that disconnects while a request transaction is open cancels the
// request context. The deferred rollback must still reach the server: with
// the cancelled context pgx cannot send ROLLBACK and discards the connection.
func TestRequestRollbackSurvivesAClientDisconnect(t *testing.T) {
	f := newIntegrationFixture(t)
	ctx, disconnect := context.WithCancel(f.ctx)
	defer disconnect()
	tracer := &disconnectTracer{match: "core.record_audit_event", disconnect: disconnect}
	config := f.pool.Config().Copy()
	config.MaxConns, config.MinConns = 1, 0
	config.ConnConfig.Tracer = tracer
	traced, err := pgxpool.NewWithConfig(f.ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer traced.Close()
	s := &Server{Pool: traced}
	requestCtx := audit.WithRequest(audit.WithActor(context.WithValue(ctx, identityKey, f.identity), f.identity.UserID, f.identity.HouseholdID), value.UUID())
	request := httptest.NewRequestWithContext(requestCtx, http.MethodGet, "/api/v1/core/export.zip", nil)
	if err = s.recordExport(request, "households", "household_exported"); !errors.Is(err, context.Canceled) {
		t.Fatalf("export record after the disconnect: %v, want the cancelled context", err)
	}
	tracer.mu.Lock()
	rollbacks := append([]error(nil), tracer.rollbacks...)
	tracer.mu.Unlock()
	if len(rollbacks) != 1 || rollbacks[0] != nil {
		t.Errorf("rollback after the disconnect: %v, want one rollback the server received", rollbacks)
	}
	if total := traced.Stat().TotalConns(); total != 1 {
		t.Errorf("pool connections after the rollback: %d, want the connection kept", total)
	}
}
