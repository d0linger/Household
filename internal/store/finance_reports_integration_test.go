//go:build integration

package store

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"slices"
	"testing"

	"household/internal/value"
)

// financeHistoricalReversal stores a reversal the way the legacy action wrote
// it before it used the guarded reversal: a posted reversal entry with
// reverses_entry_id and negated lines under its own reversal origin, but no
// reversal_of relation.
func financeHistoricalReversal(t *testing.T, f *recipeExpansionFixture, original string) string {
	t.Helper()
	reversal := value.UUID()
	generation := f.store.States()["expenses"].Generation
	tx, err := f.store.BeginMutation(f.ctx, f.identity, "expenses", generation)
	if err != nil {
		t.Fatal(err)
	}
	defer rollback(tx)
	var operation string
	if err = tx.QueryRow(f.ctx, `SELECT core.finance_origin_begin($1,$2,$3,$4,$5,$6,'entries',$7,'reversal',jsonb_build_array(jsonb_build_object('kind','entries','id',$8::text)),NULL)`,
		f.identity.HouseholdID, f.identity.UserID, f.identity.MembershipID, f.identity.SessionID, f.identity.AuthVersion, generation, reversal, original).Scan(&operation); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		statement string
		args      []any
	}{
		{`INSERT INTO expenses.entries(id,household_id,occurred_on,payee,description,amount_minor,kind,reverses_entry_id,created_by)
 SELECT $1,household_id,current_date,payee,'Storno: '||description,-amount_minor,'reversal',id,$3 FROM expenses.entries WHERE household_id=$4 AND id=$2`,
			[]any{reversal, original, f.identity.UserID, f.identity.HouseholdID}},
		{`INSERT INTO expenses.entry_lines(household_id,entry_id,category_id,amount_minor,note,position,created_by)
 SELECT household_id,$2,category_id,-amount_minor,note,position,$3 FROM expenses.entry_lines WHERE household_id=$1 AND entry_id=$4`,
			[]any{f.identity.HouseholdID, reversal, f.identity.UserID, original}},
		{`UPDATE expenses.entries SET state='posted',posted_at=now() WHERE household_id=$1 AND id=$2`, []any{f.identity.HouseholdID, reversal}},
	} {
		if _, err = tx.Exec(f.ctx, step.statement, step.args...); err != nil {
			t.Fatal("store a historical reversal:", err)
		}
	}
	if _, err = tx.Exec(f.ctx, `SELECT core.finance_origin_finish($1,$2,$3,$4,$5,$6,$7)`, operation,
		f.identity.HouseholdID, f.identity.UserID, f.identity.MembershipID, f.identity.SessionID, f.identity.AuthVersion, generation); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	return reversal
}

// The two cases share one isolated fixture because building it dominates the
// runtime of every store integration test.
func TestFinanceDeleteReplayAndStateFiltersAgree(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	t.Run("filter delete replay", func(t *testing.T) {
		rid := value.UUID()
		created := financeNativeApply(t, f, "filters", "save", rid, 0, FinanceFilterInput{Name: "Wiederholte Ansicht", Criteria: FinanceFilter{From: "2026-10-01", To: "2026-10-31"}})
		c, key, _ := financeNativePreview(t, f, "filters", "delete", rid, Int(created["saved_version"]), struct{}{})
		first, err := f.store.FinanceApply(f.ctx, f.identity, key, value.UUID(), c)
		if err != nil || first["current_exists"] != false {
			t.Fatal("filter delete", first, err)
		}
		again, err := f.store.FinanceApply(f.ctx, f.identity, key, value.UUID(), c)
		if err != nil {
			t.Fatal("same-key retry of an accepted filter delete", err)
		}
		status, err := f.store.FinanceOperation(f.ctx, f.identity, key)
		if err != nil {
			t.Fatal("status of an accepted filter delete", err)
		}
		replay, err := f.store.FinanceReplay(f.ctx, f.identity, key, c)
		if err != nil {
			t.Fatal("replay of an accepted filter delete", err)
		}
		for name, receipt := range map[string]Record{"retry": again, "status": status, "replay": replay} {
			for _, field := range []string{"id", "request_key", "generation", "resource", "action", "resource_id", "saved_version", "accepted_at", "current_exists", "current_version", "current_state"} {
				if fmt.Sprint(receipt[field]) != fmt.Sprint(first[field]) {
					t.Errorf("%s receipt %s = %v, the accepted receipt has %v", name, field, receipt[field], first[field])
				}
			}
		}
		if again["replayed"] != true || replay["replayed"] != true || status["replayed"] != false {
			t.Error("replay markers", again["replayed"], replay["replayed"], status["replayed"])
		}
		changed := c
		changed.Version++
		if _, err = f.store.FinanceApply(f.ctx, f.identity, key, value.UUID(), changed); !errors.Is(err, ErrConflict) {
			t.Fatal("the same key with a different delete must conflict", err)
		}
	})
	t.Run("state filters agree on historical reversals", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		historical, current := value.UUID(), value.UUID()
		financeNativeApply(t, f, "entries", "post", historical, 0, r.entry(f, "137", ""))
		financeHistoricalReversal(t, f, historical)
		posted := financeNativeApply(t, f, "entries", "post", current, 0, r.entry(f, "211", ""))
		financeNativeApply(t, f, "entries", "reverse", value.UUID(), 0, financeNativeReverse(current, Int(posted["saved_version"]), "Doppelt erfasst"))
		query := FinanceQuery{Month: "2026-10", State: "reversed", Category: r.category}
		ledgerQuery := query
		ledgerQuery.Pane = "entries"
		ledger, err := f.store.FinanceView(f.ctx, f.identity, ledgerQuery)
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, row := range ledger["rows"].([]Record) {
			ids = append(ids, String(row["id"]))
		}
		want := []string{historical, current}
		slices.Sort(ids)
		slices.Sort(want)
		if !slices.Equal(ids, want) {
			t.Fatal("ledger reversed filter", ids, want)
		}
		reportQuery := query
		reportQuery.Pane = "reports"
		report, err := f.store.FinanceView(f.ctx, f.identity, reportQuery)
		if err != nil {
			t.Fatal(err)
		}
		months := report["rows"].([]Record)
		if len(months) != 1 || months[0]["month"] != "2026-10" || months[0]["amount_minor"] != "348" {
			t.Error("report reversed filter misses a ledger entry", months)
		}
		if posted := report["totals"].(Record)["posted_consumption_minor"]; posted != "348" {
			t.Error("report total for reversed entries", posted)
		}
		overviewQuery := query
		overviewQuery.Pane = "overview"
		overview, err := f.store.FinanceView(f.ctx, f.identity, overviewQuery)
		if err != nil {
			t.Fatal(err)
		}
		if posted := overview["totals"].(Record)["posted_consumption_minor"]; posted != "348" {
			t.Error("overview total for reversed entries", posted)
		}
		export, err := f.store.FinanceExport(f.ctx, f.identity, reportQuery)
		if err != nil {
			t.Fatal(err)
		}
		records, err := csv.NewReader(bytes.NewReader(export)).ReadAll()
		if err != nil || len(records) == 0 {
			t.Fatal("read the export", len(records), err)
		}
		column := map[string]int{}
		for n, name := range records[0] {
			column[name] = n
		}
		consumption := map[string]string{}
		for _, record := range records[1:] {
			switch record[column["row_group"]] {
			case "period_consumption":
				consumption["period "+record[column["period"]]] = record[column["amount_minor"]]
			case "category_consumption":
				consumption["category "+record[column["category_id"]]] = record[column["amount_minor"]]
			}
		}
		if wantExport := map[string]string{"period 2026-10": "348", "category " + r.category: "348"}; fmt.Sprint(consumption) != fmt.Sprint(wantExport) {
			t.Error("export consumption for reversed entries", consumption, wantExport)
		}
	})
}
