//go:build integration

package store

import (
	"context"
	"slices"
	"strings"
	"testing"

	"household/internal/value"

	"github.com/jackc/pgx/v5"
)

// financeLockHookTx calls before once, just before the transaction locks an
// entry row, so a test can commit a competing change at that exact moment.
type financeLockHookTx struct {
	pgx.Tx
	before func()
	fired  bool
}

func (h *financeLockHookTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if !h.fired && strings.Contains(sql, `"expenses"."entries" t WHERE household_id=$1 AND id=$2 FOR UPDATE NOWAIT`) {
		h.fired = true
		h.before()
	}
	return h.Tx.QueryRow(ctx, sql, args...)
}

func financeRefundInput(r financeRelationsFixture, f *recipeExpansionFixture, original string, version int64, amount string) Record {
	return Record{"original_entry_id": original, "original_version": version, "entry": r.entry(f, amount, "")}
}

func TestFinanceRefundCapacityAndSourcesFollowCorrections(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	const exceeded = "Erstattung überschreitet den noch offenen Originalbetrag"
	t.Run("refunds of a corrected predecessor use the replacement's capacity", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		original := value.UUID()
		posted := financeNativeApply(t, f, "entries", "post", original, 0, r.entry(f, "100", ""))
		financeNativeApply(t, f, "entries", "refund", value.UUID(), 0, financeRefundInput(r, f, original, Int(posted["saved_version"]), "-100"))
		replacement := value.UUID()
		corrected := financeNativeApply(t, f, "entries", "correct", replacement, 0, Record{"original_entry_id": original, "original_version": posted["saved_version"],
			"reversal_id": value.UUID(), "entry": r.entry(f, "120", "")})
		version := Int(corrected["saved_version"])
		_, err := financeNativeTry(t, f, "entries", "refund", value.UUID(), 0, financeRefundInput(r, f, replacement, version, "-120"))
		financeRequireInvalid(t, err, exceeded, "refund beyond what the predecessor's refund left open")
		financeNativeApply(t, f, "entries", "refund", value.UUID(), 0, financeRefundInput(r, f, replacement, version, "-20"))
		_, err = financeNativeTry(t, f, "entries", "refund", value.UUID(), 0, financeRefundInput(r, f, replacement, version, "-1"))
		financeRequireInvalid(t, err, exceeded, "refund of a fully refunded replacement")
		if spend := r.spend(t, f); spend != "0" {
			t.Fatal("correction and refunds left spend behind", spend)
		}
	})
	t.Run("a corrected refund counts with its replacement", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		original := value.UUID()
		posted := financeNativeApply(t, f, "entries", "post", original, 0, r.entry(f, "100", ""))
		version := Int(posted["saved_version"])
		refund := value.UUID()
		refunded := financeNativeApply(t, f, "entries", "refund", refund, 0, financeRefundInput(r, f, original, version, "-40"))
		financeNativeApply(t, f, "entries", "correct", value.UUID(), 0, Record{"original_entry_id": refund, "original_version": refunded["saved_version"],
			"reversal_id": value.UUID(), "entry": r.entry(f, "-30", "")})
		_, err := financeNativeTry(t, f, "entries", "refund", value.UUID(), 0, financeRefundInput(r, f, original, version, "-71"))
		financeRequireInvalid(t, err, exceeded, "refund beyond what the corrected refund left open")
		financeNativeApply(t, f, "entries", "refund", value.UUID(), 0, financeRefundInput(r, f, original, version, "-70"))
		if spend := r.spend(t, f); spend != "0" {
			t.Fatal("refund correction and refunds left spend behind", spend)
		}
	})
	t.Run("sources are read after the original is locked", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		original := value.UUID()
		posted := financeNativeApply(t, f, "entries", "post", original, 0, r.entry(f, "100", ""))
		version := Int(posted["saved_version"])
		tx, err := f.app.Begin(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer rollback(tx)
		scope, err := readFinancialScope(f.ctx, tx, f.identity)
		if err != nil {
			t.Fatal(err)
		}
		refund := value.UUID()
		hooked := &financeLockHookTx{Tx: tx, before: func() {
			financeNativeApply(t, f, "entries", "refund", refund, 0, financeRefundInput(r, f, original, version, "-40"))
		}}
		locked, err := financeOriginalForAction(f.ctx, hooked, f.identity, scope, original, version)
		if err != nil || !hooked.fired {
			t.Fatal("lock the original", hooked.fired, err)
		}
		if sources := financeActionSources(locked, original); !slices.Contains(sources, FinanceResourceRef{Kind: "entries", ID: refund}) {
			t.Fatal("sources miss the refund committed before the lock", sources)
		}
	})
}
