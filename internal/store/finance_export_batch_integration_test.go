//go:build integration

package store

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"

	"household/internal/finance"
	"household/internal/modules"
	"household/internal/value"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// financeStatementLog records every statement a traced pool sends.
type financeStatementLog struct {
	mu         sync.Mutex
	statements []pgx.TraceQueryStartData
}

func (l *financeStatementLog) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.statements = append(l.statements, data)
	return ctx
}

func (*financeStatementLog) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (l *financeStatementLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.statements = nil
}

// count returns how many recorded statements match.
func (l *financeStatementLog) count(match func(pgx.TraceQueryStartData) bool) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, statement := range l.statements {
		if match(statement) {
			n++
		}
	}
	return n
}

// financeTracedStore opens a second store on the fixture database whose pool
// logs its statements, so a test can count round trips per row.
func financeTracedStore(t *testing.T, f *recipeExpansionFixture) (*Store, *financeStatementLog) {
	t.Helper()
	log := &financeStatementLog{}
	config := f.app.Config()
	config.ConnConfig.Tracer = log
	config.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(f.ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := New(pool, modules.Registry())
	if err = s.LoadStates(f.ctx); err != nil {
		t.Fatal(err)
	}
	return s, log
}

// financeAuthorityCallFor matches a core.finance_authority call whose source
// list contains a reference of the given kind.
func financeAuthorityCallFor(kind string) func(pgx.TraceQueryStartData) bool {
	return func(statement pgx.TraceQueryStartData) bool {
		if !strings.Contains(statement.SQL, "core.finance_authority(") {
			return false
		}
		for _, arg := range statement.Args {
			if raw, ok := arg.([]byte); ok && bytes.Contains(raw, []byte(`"kind":"`+kind+`"`)) {
				return true
			}
		}
		return false
	}
}

func TestFinanceExportAndReconciliationBatchRowStatements(t *testing.T) {
	f := newRecipeExpansionFixture(t)
	traced, log := financeTracedStore(t, f)
	t.Run("export reads payment details once per page", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		const entries = 12
		created := map[string]bool{}
		for n := range entries {
			entry := value.UUID()
			amount := strconv.Itoa(10 + 2*n)
			financeNativeApply(t, f, "entries", "post", entry, 0, r.entry(f, amount, amount))
			created[entry] = true
		}
		// Every entry pays a different amount, so a row that received another
		// entry's payment differs from its own stored payment.
		stored := map[string][2]string{}
		payments, err := f.owner.Query(f.ctx, `SELECT entry_id::text,account_id::text,payment_minor::text FROM expenses.entry_finance WHERE household_id=$1`, f.identity.HouseholdID)
		if err != nil {
			t.Fatal(err)
		}
		for payments.Next() {
			var entry, account, minor string
			if err = payments.Scan(&entry, &account, &minor); err != nil {
				t.Fatal(err)
			}
			if created[entry] {
				stored[entry] = [2]string{account, minor}
			}
		}
		if err = payments.Err(); err != nil || len(stored) != entries {
			t.Fatalf("stored payments of the new entries: %d/%v", len(stored), err)
		}
		log.reset()
		export, err := traced.FinanceExport(f.ctx, f.identity, FinanceQuery{Pane: "entries", Month: "2026-10", Category: r.category})
		if err != nil {
			t.Fatal(err)
		}
		reads := log.count(func(statement pgx.TraceQueryStartData) bool {
			return strings.Contains(statement.SQL, "FROM expenses.entry_finance WHERE household_id=$1 AND entry_id")
		})
		checks := log.count(financeAuthorityCallFor("entry_finance"))
		if reads != 1 || checks != 1 {
			t.Errorf("one page of %d paid entries used %d payment reads and %d payment authority checks; want 1 and 1", entries, reads, checks)
		}
		records, err := csv.NewReader(bytes.NewReader(export)).ReadAll()
		if err != nil || len(records) == 0 {
			t.Fatal("read the export", len(records), err)
		}
		column := map[string]int{}
		for n, name := range records[0] {
			column[name] = n
		}
		paid := 0
		for _, record := range records[1:] {
			if record[column["row_group"]] != "entry" {
				continue
			}
			want, ok := stored[record[column["id"]]]
			if !ok || want[0] != r.account || record[column["account_id"]] != want[0] || record[column["payment_native_minor"]] != want[1] ||
				record[column["native_currency"]] != "EUR" {
				t.Errorf("entry row %s lost or mixed up its payment: account %s, payment %s, currency %s; stored %v", record[column["id"]],
					record[column["account_id"]], record[column["payment_native_minor"]], record[column["native_currency"]], want)
			}
			paid++
		}
		if paid != entries {
			t.Errorf("export has %d paid entry rows, want %d", paid, entries)
		}
	})
	t.Run("reconciliation stores its items in one statement", func(t *testing.T) {
		r := newFinanceRelationsFixture(t, f)
		for range 5 {
			financeNativeApply(t, f, "entries", "post", value.UUID(), 0, r.entry(f, "7", "7"))
		}
		reconciliation := value.UUID()
		generation, stamp := financeNativeScope(t, f, "reconciliations", reconciliation, 0)
		raw, err := json.Marshal(FinanceReconciliationInput{AccountID: r.account, AccountVersion: r.accountVersion, Cutoff: "2026-10-30",
			ExternalMinor: "965", Currency: "EUR", Exponent: 2})
		if err != nil {
			t.Fatal(err)
		}
		command := FinanceCommand{Resource: "reconciliations", Action: "confirm", ID: reconciliation, Generation: generation, AccessVersion: stamp, Payload: raw}
		key := value.UUID()
		preview, err := traced.FinancePreview(f.ctx, f.identity, key, value.UUID(), command)
		if err != nil {
			t.Fatal(err)
		}
		command.ReviewHash = String(preview["impact_hash"])
		log.reset()
		if _, err = traced.FinanceApply(f.ctx, f.identity, key, value.UUID(), command); err != nil {
			t.Fatal(err)
		}
		if inserts := log.count(func(statement pgx.TraceQueryStartData) bool {
			return strings.Contains(statement.SQL, "INSERT INTO expenses.reconciliation_items")
		}); inserts != 1 {
			t.Errorf("reconciliation of 6 postings sent %d item inserts, want 1", inserts)
		}
		rows, err := f.owner.Query(f.ctx, `SELECT i.id::text,i.movement_id::text,i.amount_minor,i.reviewed_event_version,i.reviewed_movement_version,
 m.amount_minor,e.version,m.version
FROM expenses.reconciliation_items i
JOIN expenses.account_movements m ON m.household_id=i.household_id AND m.id=i.movement_id
JOIN expenses.cash_events e ON e.household_id=m.household_id AND e.id=m.event_id
WHERE i.household_id=$1 AND i.reconciliation_id=$2 ORDER BY e.occurred_on,m.id`, f.identity.HouseholdID, reconciliation)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		items := 0
		for rows.Next() {
			var id, movement string
			var amount, eventVersion, movementVersion, movementAmount, currentEvent, currentMovement int64
			if err = rows.Scan(&id, &movement, &amount, &eventVersion, &movementVersion, &movementAmount, &currentEvent, &currentMovement); err != nil {
				t.Fatal(err)
			}
			if id != finance.StableID(reconciliation, "posting/"+movement) || amount != movementAmount || eventVersion != currentEvent || movementVersion != currentMovement {
				t.Errorf("reconciliation item %s does not match its posting %s", id, movement)
			}
			items++
		}
		if err = rows.Err(); err != nil {
			t.Fatal(err)
		}
		if items != 6 {
			t.Errorf("reconciliation stored %d items, want the opening and 5 payments", items)
		}
	})
}
