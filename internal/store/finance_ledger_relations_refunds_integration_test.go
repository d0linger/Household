//go:build integration

package store

import (
	"context"
	"errors"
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

// TestFinanceRefundGuardsFollowTheCompleteCorrectionHistory gives each side
// of a refund 65 corrections, one link more than an earlier walk reached. The
// guards must still count the refund and find the live expense: a history cut
// off after 64 links let the refund count for nothing and made the refunded
// expense look like no expense at all.
//
// Every FinanceApply correction takes longer than the one before, and on a
// loaded host the 18th already exceeded a command's 20-second deadline. So
// the expense and its refund are posted natively, the 65 corrections are
// stored directly in the shape FinanceApply gives them, and the guards run on
// that history in the same owner transaction, which pauses the two tables'
// user triggers and is rolled back. The tests above cover how the commands
// call these guards.
func TestFinanceRefundGuardsFollowTheCompleteCorrectionHistory(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	const corrections = 65
	const exceeded = "Erstattung überschreitet den noch offenen Originalbetrag"
	const triggers = `SELECT coalesce(string_agg(tgrelid::regclass::text||'.'||tgname||'='||tgenabled::text,',' ORDER BY tgrelid::regclass::text,tgname),'')
 FROM pg_trigger WHERE tgrelid IN('expenses.entries'::regclass,'expenses.entry_relations'::regclass) AND NOT tgisinternal`
	// history opens the owner transaction and pauses the user triggers of
	// both tables before any row changes, as ALTER TABLE requires.
	history := func(t *testing.T) pgx.Tx {
		t.Helper()
		var before string
		if err := f.owner.QueryRow(f.ctx, triggers).Scan(&before); err != nil || before == "" {
			t.Fatal("read the entry triggers", before, err)
		}
		tx, err := f.owner.Begin(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			rollback(tx)
			var after string
			if err := f.owner.QueryRow(f.ctx, triggers).Scan(&after); err != nil || after != before {
				t.Error("rollback did not restore the entry triggers", after, err)
			}
		})
		var isolated bool
		if err = tx.QueryRow(f.ctx, `SELECT current_database()='household_test' AND session_user='household_owner' AND current_user='household_owner'`).Scan(&isolated); err != nil || !isolated {
			t.Fatal("stored correction history requires the isolated fixture owner", err)
		}
		for _, table := range []string{"entries", "entry_relations"} {
			if _, err = tx.Exec(f.ctx, `ALTER TABLE `+pgx.Identifier{"expenses", table}.Sanitize()+` DISABLE TRIGGER USER`); err != nil {
				t.Fatal(err)
			}
		}
		return tx
	}
	// correct stores the corrections of entry like FinanceApply does: a
	// posted reversal of the live entry, a posted copy as its replacement and
	// the correction_of relation between them. It returns the live end.
	correct := func(t *testing.T, tx pgx.Tx, entry string) string {
		t.Helper()
		for range corrections {
			reversal, replacement := value.UUID(), value.UUID()
			for _, step := range []struct {
				statement string
				args      []any
			}{
				{`INSERT INTO expenses.entries(id,household_id,occurred_on,payee,description,amount_minor,kind,paid_by_membership_id,money_mode,state,reverses_entry_id,posted_at,created_by)
 SELECT $3,household_id,occurred_on,payee,'Korrektur',-amount_minor,'reversal',paid_by_membership_id,money_mode,'posted',id,clock_timestamp(),created_by FROM expenses.entries WHERE household_id=$1 AND id=$2`,
					[]any{f.identity.HouseholdID, entry, reversal}},
				{`INSERT INTO expenses.entries(id,household_id,occurred_on,payee,description,amount_minor,kind,paid_by_membership_id,money_mode,state,posted_at,created_by)
 SELECT $3,household_id,occurred_on,payee,description,amount_minor,kind,paid_by_membership_id,money_mode,'posted',clock_timestamp(),created_by FROM expenses.entries WHERE household_id=$1 AND id=$2`,
					[]any{f.identity.HouseholdID, entry, replacement}},
				{`INSERT INTO expenses.entry_relations(household_id,entry_id,original_entry_id,relation,reviewed_original_version,reversal_entry_id,created_by,changed_by)
 SELECT household_id,$3,id,'correction_of',version,$4,created_by,created_by FROM expenses.entries WHERE household_id=$1 AND id=$2`,
					[]any{f.identity.HouseholdID, entry, replacement, reversal}},
			} {
				if tag, err := tx.Exec(f.ctx, step.statement, step.args...); err != nil || tag.RowsAffected() != 1 {
					t.Fatal("store a correction:", tag, err)
				}
			}
			entry = replacement
		}
		return entry
	}
	refused := func(t *testing.T, err error, message, context string) {
		t.Helper()
		var invalid Invalid
		if !errors.As(err, &invalid) || invalid.Message != message {
			t.Errorf("%s: got %v, want %q", context, err, message)
		}
	}
	counts := func(t *testing.T, tx pgx.Tx, expense, context string) {
		t.Helper()
		if total, err := financeActiveRefunds(f.ctx, tx, f.identity.HouseholdID, expense); err != nil || total != (financeRefundTotal{Count: 1, Currency: "EUR", Refunded: 40}) {
			t.Errorf("%s: active refunds %+v, %v; want the one refund of 40 EUR minor units", context, total, err)
		}
	}
	t.Run("an expense corrected 65 times keeps its refund", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		expense := value.UUID()
		posted := financeNativeApply(t, f, "entries", "post", expense, 0, r.entry(f, "100", ""))
		refund := value.UUID()
		financeNativeApply(t, f, "entries", "refund", refund, 0, financeRefundInput(r, f, expense, Int(posted["saved_version"]), "-40"))
		tx := history(t)
		live := correct(t, tx, expense)
		// The reversal guard refuses while this count is above zero.
		counts(t, tx, live, "expense 65 corrections after its refund")
		refused(t, financeCorrectionCoversRefunds(f.ctx, tx, f.identity.HouseholdID, live, r.entry(f, "30", "")),
			"Korrigierter Betrag liegt unter den bereits erstatteten Beträgen", "correction below a refund 65 corrections back")
		refused(t, financeRefundFits(f.ctx, tx, f.identity.HouseholdID, live, r.entry(f, "-61", "")), exceeded, "refund beyond what a refund 65 corrections back left open")
		if err := financeRefundFits(f.ctx, tx, f.identity.HouseholdID, live, r.entry(f, "-60", "")); err != nil {
			t.Error("refund of what a refund 65 corrections back left open", err)
		}
		if found, ok, err := financeLockRefundedExpense(f.ctx, tx, f.identity, refund); err != nil || !ok || found != live {
			t.Errorf("refund of an expense corrected 65 times counts against %q (found %v, %v), want %q", found, ok, err, live)
		}
	})
	t.Run("a refund corrected 65 times keeps counting", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		expense := value.UUID()
		posted := financeNativeApply(t, f, "entries", "post", expense, 0, r.entry(f, "100", ""))
		refund := value.UUID()
		financeNativeApply(t, f, "entries", "refund", refund, 0, financeRefundInput(r, f, expense, Int(posted["saved_version"]), "-40"))
		tx := history(t)
		live := correct(t, tx, refund)
		counts(t, tx, expense, "expense whose refund was corrected 65 times")
		refused(t, financeRefundFits(f.ctx, tx, f.identity.HouseholdID, expense, r.entry(f, "-61", "")), exceeded, "refund beyond what a refund corrected 65 times left open")
		if err := financeRefundFits(f.ctx, tx, f.identity.HouseholdID, expense, r.entry(f, "-60", "")); err != nil {
			t.Error("refund of what a refund corrected 65 times left open", err)
		}
		if found, ok, err := financeLockRefundedExpense(f.ctx, tx, f.identity, live); err != nil || !ok || found != expense {
			t.Errorf("refund corrected 65 times counts against %q (found %v, %v), want %q", found, ok, err, expense)
		}
	})
}
