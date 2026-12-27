//go:build integration

package store

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"household/internal/finance"
	"household/internal/value"
)

type financeRelationsFixture struct {
	category, account, member string
	accountVersion            int64
}

// newFinanceRelationsFixture prepares a category, a second member and an EUR
// account that opened with 1000 minor units.
func newFinanceRelationsFixture(t *testing.T, f *recipeExpansionFixture) financeRelationsFixture {
	t.Helper()
	out := financeRelationsFixture{category: financeNativeCategory(t, f), member: financeNativeMember(t, f)}
	out.account, out.accountVersion = financeNativeAccount(t, f, "EUR", 2)
	financeNativeApply(t, f, "cash", "opening", value.UUID(), 0, Record{"occurred_on": "2026-01-01", "description": "Anfangsstand zu Tagesbeginn",
		"account_id": out.account, "account_version": out.accountVersion, "native_minor": "1000", "fx": nil})
	return out
}

// entry builds a split entry. A non-empty paid amount pays it from the account.
func (r financeRelationsFixture) entry(f *recipeExpansionFixture, amount, paid string) FinanceEntryInput {
	in := financeNativeEntry(r.category, amount)
	payer := f.identity.MembershipID
	in.PaidByMembershipID = &payer
	in.Split = &finance.SplitInput{Method: "equal", Participants: []finance.Participant{{MembershipID: payer, Basis: "1"}, {MembershipID: r.member, Basis: "1"}}}
	if strings.HasPrefix(amount, "-") {
		in.Kind = "refund"
	}
	if paid != "" {
		in.Payment = &FinancePaymentInput{AccountID: r.account, AccountVersion: r.accountVersion, NativeMinor: paid}
	}
	return in
}

func (r financeRelationsFixture) balance(t *testing.T, f *recipeExpansionFixture) string {
	t.Helper()
	var balance string
	if err := f.owner.QueryRow(f.ctx, `SELECT coalesce(sum(amount_minor),0)::text FROM expenses.account_movements WHERE household_id=$1 AND account_id=$2`,
		f.identity.HouseholdID, r.account).Scan(&balance); err != nil {
		t.Fatal(err)
	}
	return balance
}

// financeLegacyReverseAction drives the legacy "Ausgleichsbuchung erstellen"
// entry action the way the generic record page does.
func financeLegacyReverseAction(t *testing.T, f *recipeExpansionFixture, entryID string, version int64, key string) (Record, error) {
	t.Helper()
	m, ok := f.store.Module("expenses")
	if !ok {
		t.Fatal("expenses module is not registered")
	}
	e, ok := m.Entity("entries")
	if !ok {
		t.Fatal("expenses entries entity is not registered")
	}
	var generation int64
	if err := f.owner.QueryRow(f.ctx, `SELECT data_generation FROM core.module_states WHERE household_id=$1 AND module_id='expenses'`,
		f.identity.HouseholdID).Scan(&generation); err != nil {
		t.Fatal(err)
	}
	return f.store.Action(f.ctx, f.identity, m, e, entryID, "reverse", key, value.UUID(), Mutation{Data: map[string]json.RawMessage{}, Version: version, Generation: generation})
}

// financeNativeTry previews and applies a finance command and returns the
// first error instead of failing the test.
func financeNativeTry(t *testing.T, f *recipeExpansionFixture, resource, action, rid string, version int64, input any) (Record, error) {
	t.Helper()
	generation, stamp := financeNativeScope(t, f, resource, rid, version)
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	c := FinanceCommand{Resource: resource, Action: action, ID: rid, Version: version, Generation: generation, AccessVersion: stamp, Payload: raw}
	key := value.UUID()
	preview, err := f.store.FinancePreview(f.ctx, f.identity, key, value.UUID(), c)
	if err != nil {
		return nil, err
	}
	c.ReviewHash = String(preview["impact_hash"])
	return f.store.FinanceApply(f.ctx, f.identity, key, value.UUID(), c)
}

func financeRequireInvalid(t *testing.T, err error, message, context string) {
	t.Helper()
	var invalid Invalid
	if !errors.As(err, &invalid) || invalid.Message != message {
		t.Fatalf("%s: got %v, want %q", context, err, message)
	}
}

func financeNativeReverse(entryID string, version int64, reason string) Record {
	return Record{"original_entry_id": entryID, "original_version": version, "occurred_on": "2026-10-31", "reason": reason}
}

// spend sums the posted category lines of this fixture's category, which
// reversals and refunds copy, so it is independent of other fixtures.
func (r financeRelationsFixture) spend(t *testing.T, f *recipeExpansionFixture) string {
	t.Helper()
	var spend string
	if err := f.owner.QueryRow(f.ctx, `SELECT coalesce(sum(l.amount_minor),0)::text FROM expenses.entry_lines l
 JOIN expenses.entries e ON e.household_id=l.household_id AND e.id=l.entry_id
 WHERE l.household_id=$1 AND l.category_id=$2 AND e.state='posted'`, f.identity.HouseholdID, r.category).Scan(&spend); err != nil {
		t.Fatal(err)
	}
	return spend
}

func TestFinanceLegacyReverseNegatesPaymentSplitAndRelation(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	// Pick a zone whose civil day differs from the UTC day for at least the
	// next hour, so a reversal dated with the server's current_date is caught.
	zone := "Pacific/Kiritimati"
	if time.Now().UTC().Hour() < 10 {
		zone = "Pacific/Pago_Pago"
	}
	if _, err := f.owner.Exec(f.ctx, `UPDATE core.households SET timezone=$2 WHERE id=$1`, f.identity.HouseholdID, zone); err != nil {
		t.Fatal(err)
	}
	t.Run("paid split expense", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		entry := value.UUID()
		posted := financeNativeApply(t, f, "entries", "post", entry, 0, r.entry(f, "100", "100"))
		if balance := r.balance(t, f); balance != "900" {
			t.Fatal("paid expense did not debit the account", balance)
		}
		key := value.UUID()
		reversal, err := financeLegacyReverseAction(t, f, entry, Int(posted["saved_version"]), key)
		if err != nil {
			t.Fatal("legacy reversal of a paid expense failed", err)
		}
		reversalID := String(reversal["id"])
		if !value.ValidUUID(reversalID) || reversal["kind"] != "reversal" || reversal["state"] != "posted" || String(reversal["reverses_entry_id"]) != entry ||
			Int(reversal["amount_minor"]) != -100 {
			t.Fatal("legacy reversal did not return the posted reversal row", reversal)
		}
		if balance, spend := r.balance(t, f), r.spend(t, f); balance != "1000" || spend != "0" {
			t.Fatal("legacy reversal left the payment movement or spend behind", balance, spend)
		}
		var householdDay bool
		var relations, money, cash, shareMembers, unbalancedMembers, events, searchRows, audits, proofs int
		if err = f.owner.QueryRow(f.ctx, `SELECT
 (SELECT e.occurred_on=(e.created_at AT TIME ZONE h.timezone)::date FROM expenses.entries e JOIN core.households h ON h.id=e.household_id WHERE e.household_id=$1 AND e.id=$2),
 (SELECT count(*) FROM expenses.entry_relations WHERE household_id=$1 AND entry_id=$2 AND original_entry_id=$3 AND relation='reversal_of'),
 (SELECT count(*) FROM expenses.entry_finance WHERE household_id=$1 AND entry_id=$2 AND original_minor=-100 AND payment_minor=100 AND account_id=$4),
 (SELECT count(*) FROM expenses.cash_events c JOIN expenses.cash_events o ON o.household_id=c.household_id AND o.id=c.reverses_event_id
  WHERE c.household_id=$1 AND c.entry_id=$2 AND c.event_kind='reversal' AND c.state='posted' AND o.entry_id=$3),
 (SELECT count(*) FROM expenses.entry_person_shares p JOIN expenses.entry_split_sets s ON s.household_id=p.household_id AND s.id=p.split_set_id AND s.active
  WHERE p.household_id=$1 AND p.entry_id=$2),
 (SELECT count(*) FROM (SELECT p.membership_id FROM expenses.entry_person_shares p JOIN expenses.entry_split_sets s ON s.household_id=p.household_id AND s.id=p.split_set_id AND s.active
  WHERE p.household_id=$1 AND p.entry_id IN($2,$3) GROUP BY p.membership_id HAVING sum(p.share_minor)<>0) unbalanced),
 (SELECT count(*) FROM core.outbox_events WHERE household_id=$1 AND module_id='expenses' AND event_type='record_changed' AND payload->>'id'=$2::text),
 (SELECT count(*) FROM core.search_documents WHERE household_id=$1 AND module_id='expenses' AND resource_type='entries' AND resource_id=$2),
 (SELECT count(*) FROM core.audit_log WHERE household_id=$1 AND module_id='expenses' AND resource_id=$3 AND action='reverse'),
 (SELECT count(*) FROM core.finance_operations WHERE household_id=$1 AND request_key=$5 AND resource_id=$2)`,
			f.identity.HouseholdID, reversalID, entry, r.account, key).Scan(&householdDay, &relations, &money, &cash, &shareMembers, &unbalancedMembers, &events, &searchRows, &audits, &proofs); err != nil {
			t.Fatal(err)
		}
		if !householdDay {
			t.Fatal("legacy reversal is not dated on the household's civil day")
		}
		if relations != 1 || money != 1 || cash != 1 || shareMembers != 2 || unbalancedMembers != 0 {
			t.Fatal("legacy reversal left money, cash, split or relation facts behind", relations, money, cash, shareMembers, unbalancedMembers)
		}
		if events != 1 || searchRows != 1 || audits != 1 || proofs != 1 {
			t.Fatal("legacy reversal projection, audit or replay proof is not recorded exactly once", events, searchRows, audits, proofs)
		}
		replayed, err := financeLegacyReverseAction(t, f, entry, Int(posted["saved_version"]), key)
		if err != nil || String(replayed["id"]) != reversalID || r.balance(t, f) != "1000" {
			t.Fatal("legacy reversal replay failed or repeated effects", replayed, err)
		}
	})
	t.Run("maximal description", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		in := r.entry(f, "100", "")
		in.Description = strings.Repeat("Ä", 300)
		entry := value.UUID()
		posted := financeNativeApply(t, f, "entries", "post", entry, 0, in)
		reversal, err := financeLegacyReverseAction(t, f, entry, Int(posted["saved_version"]), value.UUID())
		if err != nil {
			t.Fatal("legacy reversal of an expense with a 300-character description failed", err)
		}
		description := []rune(String(reversal["description"]))
		if len(description) != 300 || !strings.HasPrefix(string(description), "Storno: Ausgleichsbuchung · Ä") {
			t.Fatal("legacy reversal description is not bounded to 300 characters", len(description), string(description))
		}
	})
}

func TestFinanceReverseRefusesActiveRefundsAndRepeats(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	t.Run("active refund", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		entry := value.UUID()
		posted := financeNativeApply(t, f, "entries", "post", entry, 0, r.entry(f, "100", "100"))
		version := Int(posted["saved_version"])
		refund := value.UUID()
		refunded := financeNativeApply(t, f, "entries", "refund", refund, 0, Record{"original_entry_id": entry, "original_version": version, "entry": r.entry(f, "-40", "40")})
		if balance := r.balance(t, f); balance != "940" {
			t.Fatal("refund did not credit the account", balance)
		}
		_, err := financeNativeTry(t, f, "entries", "reverse", value.UUID(), 0, financeNativeReverse(entry, version, "Rückgabe"))
		financeRequireInvalid(t, err, "Erstattungen zuerst stornieren", "native reversal with an active refund")
		_, err = financeLegacyReverseAction(t, f, entry, version, value.UUID())
		financeRequireInvalid(t, err, "Erstattungen zuerst stornieren", "legacy reversal with an active refund")
		if balance, spend := r.balance(t, f), r.spend(t, f); balance != "940" || spend != "60" {
			t.Fatal("refused reversal left effects", balance, spend)
		}
		financeNativeApply(t, f, "entries", "reverse", value.UUID(), 0, financeNativeReverse(refund, Int(refunded["saved_version"]), "Erstattung zurückgenommen"))
		if _, err = financeLegacyReverseAction(t, f, entry, version, value.UUID()); err != nil {
			t.Fatal("legacy reversal after reversing the refund failed", err)
		}
		if balance, spend := r.balance(t, f), r.spend(t, f); balance != "1000" || spend != "0" {
			t.Fatal("reversal chain did not restore the opening balance and spend", balance, spend)
		}
	})
	t.Run("double reversal", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		entry := value.UUID()
		posted := financeNativeApply(t, f, "entries", "post", entry, 0, r.entry(f, "100", "100"))
		version := Int(posted["saved_version"])
		if _, err := financeLegacyReverseAction(t, f, entry, version, value.UUID()); err != nil {
			t.Fatal("first legacy reversal failed", err)
		}
		before, spend := r.balance(t, f), r.spend(t, f)
		_, err := financeLegacyReverseAction(t, f, entry, version, value.UUID())
		financeRequireInvalid(t, err, "Die Buchung wurde bereits storniert", "second legacy reversal")
		_, err = financeNativeTry(t, f, "entries", "reverse", value.UUID(), 0, financeNativeReverse(entry, version, "Doppelt"))
		financeRequireInvalid(t, err, "Die Buchung wurde bereits storniert", "native reversal after a legacy reversal")
		if r.balance(t, f) != before || r.spend(t, f) != spend {
			t.Fatal("refused double reversal changed the ledger", before, spend)
		}
	})
}

func TestFinanceReverseCountsRefundsAcrossCorrections(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	t.Run("refund of a corrected predecessor", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		original := value.UUID()
		posted := financeNativeApply(t, f, "entries", "post", original, 0, r.entry(f, "100", ""))
		refund := value.UUID()
		refunded := financeNativeApply(t, f, "entries", "refund", refund, 0, Record{"original_entry_id": original, "original_version": posted["saved_version"], "entry": r.entry(f, "-100", "")})
		replacement := value.UUID()
		corrected := financeNativeApply(t, f, "entries", "correct", replacement, 0, Record{"original_entry_id": original, "original_version": posted["saved_version"],
			"reversal_id": value.UUID(), "entry": r.entry(f, "120", "")})
		_, err := financeNativeTry(t, f, "entries", "reverse", value.UUID(), 0, financeNativeReverse(replacement, Int(corrected["saved_version"]), "Rückgabe"))
		financeRequireInvalid(t, err, "Erstattungen zuerst stornieren", "reversal of a replacement whose predecessor keeps a refund")
		financeNativeApply(t, f, "entries", "reverse", value.UUID(), 0, financeNativeReverse(refund, Int(refunded["saved_version"]), "Erstattung zurückgenommen"))
		financeNativeApply(t, f, "entries", "reverse", value.UUID(), 0, financeNativeReverse(replacement, Int(corrected["saved_version"]), "Rückgabe"))
		if spend := r.spend(t, f); spend != "0" {
			t.Fatal("correction chain reversal left spend behind", spend)
		}
	})
	t.Run("corrected refund", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		original := value.UUID()
		posted := financeNativeApply(t, f, "entries", "post", original, 0, r.entry(f, "100", ""))
		refund := value.UUID()
		refunded := financeNativeApply(t, f, "entries", "refund", refund, 0, Record{"original_entry_id": original, "original_version": posted["saved_version"], "entry": r.entry(f, "-40", "")})
		replacement := value.UUID()
		corrected := financeNativeApply(t, f, "entries", "correct", replacement, 0, Record{"original_entry_id": refund, "original_version": refunded["saved_version"],
			"reversal_id": value.UUID(), "entry": r.entry(f, "-30", "")})
		_, err := financeLegacyReverseAction(t, f, original, Int(posted["saved_version"]), value.UUID())
		financeRequireInvalid(t, err, "Erstattungen zuerst stornieren", "reversal while a corrected refund is active")
		financeNativeApply(t, f, "entries", "reverse", value.UUID(), 0, financeNativeReverse(replacement, Int(corrected["saved_version"]), "Erstattung zurückgenommen"))
		if _, err = financeLegacyReverseAction(t, f, original, Int(posted["saved_version"]), value.UUID()); err != nil {
			t.Fatal("reversal after reversing the corrected refund failed", err)
		}
		if spend := r.spend(t, f); spend != "0" {
			t.Fatal("refund correction chain reversal left spend behind", spend)
		}
	})
}
