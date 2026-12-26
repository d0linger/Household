package audit

import (
	"context"
	"fmt"
	"io"
	"net"
	"testing"

	"household/internal/value"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestContextIdentity(t *testing.T) {
	t.Parallel()
	user, household, request := value.UUID(), value.UUID(), value.UUID()
	ctx := WithActor(WithRequest(context.Background(), request), user, household)
	actor, err := validated(ctx)
	if err != nil || actor.userID != user || actor.householdID != household || actor.requestID != request || actor.kind != "user" {
		t.Fatalf("bound context = %#v, %v", actor, err)
	}
	worker, err := validated(WithSystem(ctx, "worker"))
	if err != nil || worker.userID != "" || worker.householdID != "" || worker.requestID != request || worker.kind != "worker" {
		t.Fatalf("worker retained user identity: %#v, %v", worker, err)
	}
	unchanged, err := validated(ctx)
	if err != nil || unchanged != actor {
		t.Fatal("deriving worker context changed the original request")
	}
	operator, err := validated(WithHousehold(WithSystem(ctx, "operator"), household))
	if err != nil || operator.userID != "" || operator.householdID != household || operator.kind != "operator" {
		t.Fatalf("operator scope claims a user: %#v, %v", operator, err)
	}
}

func TestContextRejectsInvalidIdentity(t *testing.T) {
	t.Parallel()
	uid, hid := value.UUID(), value.UUID()
	tests := []struct {
		name string
		ctx  context.Context
	}{
		{"user", WithActor(context.Background(), "invalid", hid)},
		{"household", WithActor(context.Background(), uid, "")},
		{"request", WithRequest(context.Background(), "injected request")},
		{"kind", WithSystem(context.Background(), "untrusted")},
		{"operator household", WithHousehold(WithSystem(context.Background(), "operator"), "invalid")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := validated(test.ctx); err == nil {
				t.Fatal("invalid context accepted")
			}
		})
	}
}

func TestSystemContextGeneratesIndependentRequestIDs(t *testing.T) {
	t.Parallel()
	first, err := validated(context.Background())
	if err != nil || !value.ValidUUID(first.requestID) || first.kind != "system" {
		t.Fatalf("default system context invalid: %#v, %v", first, err)
	}
	second, err := validated(context.Background())
	if err != nil || second.requestID == first.requestID {
		t.Fatal("independent transactions reused an implicit request ID")
	}
}

// commitRecorder records the context a commit runs with.
type commitRecorder struct {
	pgx.Tx
	err      error
	deadline bool
}

func (c *commitRecorder) Commit(ctx context.Context) error {
	c.err = ctx.Err()
	_, c.deadline = ctx.Deadline()
	return nil
}

// A closed request or a stopping worker cut the commit of files it had
// written short (G003); the commit now outlives the caller's context, bounded
// by its own deadline.
func TestCommitDetachedOutlivesTheCallerContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var tx commitRecorder
	if err := CommitDetached(ctx, &tx); err != nil || tx.err != nil || !tx.deadline {
		t.Fatalf("commit error=%v, commit context error=%v, bounded=%v", err, tx.err, tx.deadline)
	}
}

// Only an error the server reported for the commit, or a transaction that had
// already failed, proves that nothing was committed.
func TestCommitFailed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		err    error
		failed bool
	}{
		{"server rejected the commit", &pgconn.PgError{Severity: "FEHLER", SeverityUnlocalized: "ERROR", Code: "23514"}, true},
		{"wrapped server rejection", fmt.Errorf("commit: %w", &pgconn.PgError{SeverityUnlocalized: "ERROR", Code: "40001"}), true},
		{"server without unlocalized severity", &pgconn.PgError{Severity: "ERROR", Code: "23505"}, true},
		{"session ended after a commit", &pgconn.PgError{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "57P01"}, false},
		{"transaction had already failed", pgx.ErrTxCommitRollback, true},
		{"deadline expired", context.DeadlineExceeded, false},
		{"caller canceled", context.Canceled, false},
		{"connection lost", io.ErrUnexpectedEOF, false},
		{"connection closed", net.ErrClosed, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := CommitFailed(tc.err); got != tc.failed {
				t.Fatalf("CommitFailed(%v) = %v, want %v", tc.err, got, tc.failed)
			}
		})
	}
}
