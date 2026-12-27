package store

import "testing"

func TestFinanceShiftPlaceholdersKeepsHouseholdParameter(t *testing.T) {
	got := financeShiftPlaceholders("c.household_id=$1 AND c.id=$2 AND c.x>$10", 3)
	if want := "c.household_id=$1 AND c.id=$5 AND c.x>$13"; got != want {
		t.Fatalf("financeShiftPlaceholders = %q, want %q", got, want)
	}
}

// BenchmarkFinanceShiftPlaceholders measures one shift of an income filter,
// which every entries page and export page performs.
func BenchmarkFinanceShiftPlaceholders(b *testing.B) {
	sql := "c.household_id=$1 AND c.event_kind='income' AND c.occurred_on>=$2::date AND c.occurred_on<=$3::date AND (c.payee ILIKE $4 ESCAPE '\\')"
	b.ReportAllocs()
	for b.Loop() {
		financeShiftPlaceholders(sql, 7)
	}
}
