//go:build integration

package store

import (
	"errors"
	"testing"

	"household/internal/value"

	"github.com/jackc/pgx/v5/pgconn"
)

// TestFinanceArtifactHistorySourcesAreSensitive prepares an artifact from an
// audit reference and from an import row. An audit reference has no resource
// ID and an import row a row number, so the resource lookup either failed in
// the database or missed the row; both now count as finance history.
func TestFinanceArtifactHistorySourcesAreSensitive(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	for _, tc := range []struct {
		name string
		ref  FinanceResourceRef
	}{
		{"audit reference", FinanceResourceRef{Kind: "audit", AuditID: 1}},
		{"import row", FinanceResourceRef{Kind: "import_row", ID: value.UUID(), RowNumber: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := f.store.BeginMutation(f.ctx, f.identity, "expenses", f.store.States()["expenses"].Generation)
			if err != nil {
				t.Fatal(err)
			}
			defer rollback(tx)
			operation, err := f.store.PrepareFinanceArtifact(f.ctx, tx, f.identity, "attachment", value.UUID(), []FinanceResourceRef{tc.ref})
			var database *pgconn.PgError
			if errors.As(err, &database) {
				t.Fatalf("history source reached the database as a malformed lookup: %v", err)
			}
			if err == nil && operation == "" {
				t.Fatal("history source was classified as not sensitive")
			}
			if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrForbidden) {
				t.Fatalf("history source failed without a domain error: %v", err)
			}
		})
	}
}
