//go:build integration

package web

import (
	"encoding/json"
	"testing"

	"household/internal/expenseedit"
	"household/internal/finance"
	"household/internal/store"
	"household/internal/value"
)

// These helpers book Finance changes through the reviewed Finance commands.
// The notification and Fuel integration tests share them, so they build
// without the testtools tag.

func notificationFinanceWebApply(t *testing.T, f *integrationFixture, resource, action, rid string, version int64, input any) store.Record {
	t.Helper()
	kind := resource
	if resource == "budgets" {
		kind = "category_budgets"
	}
	refs, intent := []store.FinanceResourceRef{}, "view"
	if version > 0 {
		refs, intent = []store.FinanceResourceRef{{Kind: kind, ID: rid}}, "edit"
	}
	encoded, err := json.Marshal(refs)
	if err != nil {
		t.Fatal(err)
	}
	gen := f.app.Store.States()["expenses"].Generation
	var stamp string
	err = f.pool.QueryRow(f.ctx, `SELECT core.finance_authority($1,$2,$3,$4,$5,$6,$7::jsonb,$8)`,
		f.identity.HouseholdID, f.identity.UserID, f.identity.MembershipID, f.identity.SessionID, f.identity.AuthVersion, gen, encoded, intent).Scan(&stamp)
	if err != nil {
		t.Fatal("current reviewed Finance command authority", err)
	}
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	command := store.FinanceCommand{Resource: resource, Action: action, ID: rid, Version: version, Generation: gen, AccessVersion: stamp, Payload: raw}
	if resource == "budgets" && version == 0 {
		command.InitialAccess = &store.FinanceInitialAccess{AccessMode: "household", ResponsibleMembershipID: &f.identity.MembershipID, Grants: []store.FinanceInitialGrant{}}
	}
	return notificationFinanceWebCommand(t, f, command)
}

func notificationFinanceWebCommand(t *testing.T, f *integrationFixture, command store.FinanceCommand) store.Record {
	t.Helper()
	key := value.UUID()
	preview, err := f.app.Store.FinancePreview(f.ctx, f.identity, key, value.UUID(), command)
	if err != nil {
		t.Fatal("actual Finance preview", command.Resource, command.Action, err)
	}
	command.ReviewHash = store.String(preview["impact_hash"])
	result, err := f.app.Store.FinanceApply(f.ctx, f.identity, key, value.UUID(), command)
	if err != nil {
		t.Fatal("actual reviewed Finance apply", command.Resource, command.Action, err)
	}
	return result
}

func notificationFinanceWebEntry(t *testing.T, f *integrationFixture, category, amount string) store.FinanceEntryInput {
	t.Helper()
	var day string
	if err := f.pool.QueryRow(f.ctx, `SELECT to_char(clock_timestamp() AT TIME ZONE timezone,'YYYY-MM-DD') FROM core.households WHERE id=$1`, f.identity.HouseholdID).Scan(&day); err != nil {
		t.Fatal(err)
	}
	return store.FinanceEntryInput{OccurredOn: day, Description: "PRIVATE-FINANCE invoice", Payee: "PRIVATE-FINANCE recipient", Kind: "expense",
		Money: finance.MoneyInput{Currency: "EUR", Exponent: 2, Minor: amount}, Lines: []store.FinanceEntryLineInput{{ID: value.UUID(), CategoryID: category, OriginalMinor: amount}},
		Baseline: []expenseedit.LineVersion{}, Removed: []expenseedit.LineVersion{}}
}
