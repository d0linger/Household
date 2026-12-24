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

// TestFinanceCorrectionsKeepRefundsCovered corrects both sides of a refund. A
// corrected expense hands its refunds to the replacement, which must cover
// them; a corrected refund must fit what the expense, or the expense's
// replacement, still leaves open once the old refund is reversed.
func TestFinanceCorrectionsKeepRefundsCovered(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	const exceeded = "Erstattung überschreitet den noch offenen Originalbetrag"
	const refundKind = "Erstattungsbetrag in der ursprünglichen Währung prüfen"
	correct := func(r financeRelationsFixture, original string, version int64, replacement FinanceEntryInput) (Record, error) {
		return financeNativeTry(t, f, "entries", "correct", value.UUID(), 0, Record{"original_entry_id": original, "original_version": version,
			"reversal_id": value.UUID(), "entry": replacement})
	}
	t.Run("an expense correction covers its refunds", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		original := value.UUID()
		posted := financeNativeApply(t, f, "entries", "post", original, 0, r.entry(f, "100", ""))
		version := Int(posted["saved_version"])
		financeNativeApply(t, f, "entries", "refund", value.UUID(), 0, financeRefundInput(r, f, original, version, "-80"))
		_, err := correct(r, original, version, r.entry(f, "50", ""))
		financeRequireInvalid(t, err, "Korrigierter Betrag liegt unter den bereits erstatteten Beträgen", "correction below the active refunds")
		_, err = correct(r, original, version, r.entry(f, "-50", ""))
		financeRequireInvalid(t, err, "Korrektur einer erstatteten Ausgabe als Ausgabe in der Erstattungswährung erfassen", "correction of a refunded expense into a refund")
		foreign := r.entry(f, "100", "")
		foreign.Money.Currency = "USD"
		_, err = correct(r, original, version, foreign)
		financeRequireInvalid(t, err, "Korrektur einer erstatteten Ausgabe als Ausgabe in der Erstattungswährung erfassen", "correction of a refunded expense into another currency")
		if spend := r.spend(t, f); spend != "20" {
			t.Fatal("refused corrections changed the spend", spend)
		}
		if _, err = correct(r, original, version, r.entry(f, "80", "")); err != nil {
			t.Fatal("correction down to the refunded amount failed", err)
		}
		if spend := r.spend(t, f); spend != "0" {
			t.Fatal("correction to the refunded amount left spend behind", spend)
		}
	})
	t.Run("a refund correction stays within the expense", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		original := value.UUID()
		posted := financeNativeApply(t, f, "entries", "post", original, 0, r.entry(f, "100", ""))
		version := Int(posted["saved_version"])
		refund := value.UUID()
		refunded := financeNativeApply(t, f, "entries", "refund", refund, 0, financeRefundInput(r, f, original, version, "-40"))
		financeNativeApply(t, f, "entries", "refund", value.UUID(), 0, financeRefundInput(r, f, original, version, "-50"))
		refundVersion := Int(refunded["saved_version"])
		_, err := correct(r, refund, refundVersion, r.entry(f, "-60", ""))
		financeRequireInvalid(t, err, exceeded, "refund correction beyond the expense")
		_, err = correct(r, refund, refundVersion, r.entry(f, "40", ""))
		financeRequireInvalid(t, err, refundKind, "refund corrected into an expense")
		if spend := r.spend(t, f); spend != "10" {
			t.Fatal("refused refund corrections changed the spend", spend)
		}
		if _, err = correct(r, refund, refundVersion, r.entry(f, "-50", "")); err != nil {
			t.Fatal("refund correction up to the expense failed", err)
		}
		if spend := r.spend(t, f); spend != "0" {
			t.Fatal("refund correction up to the expense left spend behind", spend)
		}
	})
	t.Run("a refund correction uses the corrected expense's amount", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		original := value.UUID()
		posted := financeNativeApply(t, f, "entries", "post", original, 0, r.entry(f, "100", ""))
		refund := value.UUID()
		refunded := financeNativeApply(t, f, "entries", "refund", refund, 0, financeRefundInput(r, f, original, Int(posted["saved_version"]), "-40"))
		if _, err := correct(r, original, Int(posted["saved_version"]), r.entry(f, "60", "")); err != nil {
			t.Fatal("correction above the refund failed", err)
		}
		_, err := correct(r, refund, Int(refunded["saved_version"]), r.entry(f, "-70", ""))
		financeRequireInvalid(t, err, exceeded, "refund correction beyond the corrected expense")
		if _, err = correct(r, refund, Int(refunded["saved_version"]), r.entry(f, "-60", "")); err != nil {
			t.Fatal("refund correction up to the corrected expense failed", err)
		}
		if spend := r.spend(t, f); spend != "0" {
			t.Fatal("corrections on both sides left spend behind", spend)
		}
	})
}
