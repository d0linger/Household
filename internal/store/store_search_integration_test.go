//go:build integration

package store

import (
	"slices"
	"testing"

	"household/internal/value"
)

// TestSearchesMatchWildcardCharactersLiterally searches for text containing
// the LIKE wildcards % and _ and a backslash in the generic list (shopping
// lists), its financial branch (entries) and the document target picker
// (vehicles). Each must find exactly the records containing that text.
func TestSearchesMatchWildcardCharactersLiterally(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	names := []string{"SYNTHETIC 50% Rabatt", "SYNTHETIC 500 Rabatt", "SYNTHETIC a_b", "SYNTHETIC axb", `SYNTHETIC C:\temp`, "SYNTHETIC C:temp"}
	cases := map[string][]string{
		"50%":     {"SYNTHETIC 50% Rabatt"},
		"a_b":     {"SYNTHETIC a_b"},
		`C:\temp`: {`SYNTHETIC C:\temp`},
		"Rabatt":  {"SYNTHETIC 50% Rabatt", "SYNTHETIC 500 Rabatt"},
	}
	check := func(t *testing.T, search func(string) []string) {
		t.Helper()
		for query, want := range cases {
			got := search(query)
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("search %q found %q, want %q", query, got, want)
			}
		}
	}
	t.Run("generic list", func(t *testing.T) {
		for _, name := range names {
			if _, err := f.owner.Exec(f.ctx, `INSERT INTO shopping.lists(household_id,name,created_by) VALUES($1,$2,$3)`, f.identity.HouseholdID, name, f.identity.UserID); err != nil {
				t.Fatal(err)
			}
		}
		m, _ := f.store.Module("shopping")
		e, ok := m.Entity("lists")
		if !ok {
			t.Fatal("shopping lists entity is not registered")
		}
		check(t, func(query string) []string {
			list, err := f.store.List(f.ctx, f.identity, m, e, query, 50, 0)
			if err != nil {
				t.Fatal("list search", query, err)
			}
			var found []string
			for _, record := range list {
				found = append(found, String(record["name"]))
			}
			return found
		})
	})
	t.Run("financial list", func(t *testing.T) {
		category := financeNativeCategory(t, f)
		for _, name := range names {
			in := financeNativeEntry(category, "100")
			in.Description = name
			financeNativeApply(t, f, "entries", "save", value.UUID(), 0, in)
		}
		m, _ := f.store.Module("expenses")
		e, ok := m.Entity("entries")
		if !ok {
			t.Fatal("expenses entries entity is not registered")
		}
		check(t, func(query string) []string {
			list, err := f.store.List(f.ctx, f.identity, m, e, query, 50, 0)
			if err != nil {
				t.Fatal("financial list search", query, err)
			}
			var found []string
			for _, record := range list {
				found = append(found, String(record["description"]))
			}
			return found
		})
	})
	t.Run("document targets", func(t *testing.T) {
		for _, name := range names {
			notificationFuelVehicle(t, f, "", Record{"name": name})
		}
		check(t, func(query string) []string {
			out, err := f.store.DocumentTargets(f.ctx, f.identity, "fuel", "vehicles", query)
			if err != nil {
				t.Fatal("document target search", query, err)
			}
			items, ok := out["items"].([]Record)
			if !ok {
				t.Fatalf("document targets %T", out["items"])
			}
			var found []string
			for _, item := range items {
				found = append(found, String(item["title"]))
			}
			return found
		})
	})
}
