//go:build integration

package web

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"household/internal/audit"
	"household/internal/value"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// disconnectTracer cancels the request context when a matching statement
// starts, as a client disconnect would between two statements, and records
// how the transaction's rollback ended and on which connection.
type disconnectTracer struct {
	mu            sync.Mutex
	match         string
	disconnect    context.CancelFunc
	rollbacks     []error
	rollbackConns []*pgx.Conn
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

func (d *disconnectTracer) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData) {
	if ctx.Value(rollbackStatement{}) == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rollbacks = append(d.rollbacks, data.Err)
	d.rollbackConns = append(d.rollbackConns, conn)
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

// stallConn swallows every write once stalled, as a network that stops
// delivering does; a read then waits for an answer that never comes until a
// deadline ends it.
type stallConn struct {
	net.Conn
	stalled atomic.Bool
}

func (c *stallConn) Write(b []byte) (int, error) {
	if c.stalled.Load() {
		return len(b), nil
	}
	return c.Conn.Write(b)
}

// When the connection stops answering after the disconnect, the deferred
// rollback must not keep the handler waiting: it gives up after its own
// deadline and pgx discards the connection. Without a deadline only the
// server's idle-in-transaction timeout (15 s) would end the wait here, and
// nothing would on a network that also stops delivering the server's answer.
func TestRequestRollbackGivesUpOnAStalledConnection(t *testing.T) {
	f := newIntegrationFixture(t)
	ctx, disconnect := context.WithCancel(f.ctx)
	defer disconnect()
	var mu sync.Mutex
	var conns []*stallConn
	// Only connections open at the disconnect stall; later ones work.
	stall := func() {
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range conns {
			conn.stalled.Store(true)
		}
	}
	tracer := &disconnectTracer{match: "core.record_audit_event", disconnect: func() { stall(); disconnect() }}
	config := f.pool.Config().Copy()
	config.MaxConns, config.MinConns = 1, 0
	config.ConnConfig.Tracer = tracer
	var dialer net.Dialer
	config.ConnConfig.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		raw, err := dialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		conn := &stallConn{Conn: raw}
		mu.Lock()
		conns = append(conns, conn)
		mu.Unlock()
		return conn, nil
	}
	traced, err := pgxpool.NewWithConfig(f.ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer traced.Close()
	s := &Server{Pool: traced}
	requestCtx := audit.WithRequest(audit.WithActor(context.WithValue(ctx, identityKey, f.identity), f.identity.UserID, f.identity.HouseholdID), value.UUID())
	request := httptest.NewRequestWithContext(requestCtx, http.MethodGet, "/api/v1/core/export.zip", nil)
	started := time.Now()
	done := make(chan error, 1)
	go func() { done <- s.recordExport(request, "households", "household_exported") }()
	select {
	case err = <-done:
	case <-time.After(10 * time.Second):
		mu.Lock()
		for _, conn := range conns {
			_ = conn.Close()
		}
		mu.Unlock()
		t.Fatalf("the deferred rollback still waited for the stalled connection after 10 s; closing it ended the request with %v", <-done)
	}
	t.Logf("the handler returned after %v", time.Since(started).Round(10*time.Millisecond))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("export record after the disconnect: %v, want the cancelled context", err)
	}
	tracer.mu.Lock()
	rollbacks := append([]error(nil), tracer.rollbacks...)
	rolledBack := append([]*pgx.Conn(nil), tracer.rollbackConns...)
	tracer.mu.Unlock()
	if len(rollbacks) != 1 || rollbacks[0] == nil {
		t.Fatalf("rollback on the stalled connection: %v, want one that ended with its deadline", rollbacks)
	}
	if !rolledBack[0].IsClosed() {
		t.Error("the connection of the failed rollback is still open, so the pool could hand it out again")
	}
	// The pool discards the closed connection in the background once pgx has
	// drained it, which takes at most 15 s.
	for deadline := time.Now().Add(20 * time.Second); traced.Stat().TotalConns() != 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("pool connections after the failed rollback: %d, want the stalled connection discarded", traced.Stat().TotalConns())
		}
	}
}
