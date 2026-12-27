package database

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestReadinessChecksKeepEveryContractExactlyOnce(t *testing.T) {
	expected := []string{
		"SELECT fuel.overview_ready()",
		"SELECT fuel.module_ready()",
		"SELECT shopping.repurchase_ready()",
		"SELECT shopping.barcode_ready()",
		"SELECT core.audit_ready()",
		"SELECT core.notification_foundation_ready()",
		"SELECT core.crypto_envelopes_ready(),core.security_events_ready()",
		"SELECT pantry.projection_ready()",
		"SELECT recipes.catalog_ready()",
		"SELECT core.recipe_expansion_ready()",
		"SELECT recipes.expansion_ready()",
		"SELECT pantry.cooking_stock_ready()",
		"SELECT pantry.stock_batch_ready()",
		"SELECT pantry.replenishment_ready()",
		"SELECT pantry.waste_ready()",
		"SELECT pantry.prepared_capture_ready()",
		"SELECT pantry.notification_observations_ready()",
		"SELECT fuel.notification_ready()",
		"SELECT core.notification_financial_ready()",
		"SELECT expenses.notification_ready()",
		"SELECT core.meal_reservations_ready()",
		"SELECT core.planning_bindings_ready()",
		"SELECT core.planning_purchases_ready()",
		"SELECT core.planning_participants_ready()",
		"SELECT mealplan.expansion_ready(),core.planning_extensions_ready()",
		"SELECT expenses.editing_ready()",
		"SELECT core.expense_editing_ready()",
		"SELECT expenses.financial_bindings_ready()",
		"SELECT core.financial_requirements_ready()",
		"SELECT expenses.finance_ready(),core.finance_ready()",
		"SELECT chores.expansion_ready()",
		"SELECT meters.expansion_ready()",
		"SELECT meters.notification_ready()",
		"SELECT documents.expansion_ready()",
		"SELECT documents.notification_ready()",
		"SELECT mealplan.notification_ready()",
	}
	checks := readinessChecks()
	actual := make([]string, 0, len(checks))
	for _, check := range checks {
		actual = append(actual, check.query)
		if check.inspect == "" || check.incomplete == "" || check.columns != strings.Count(check.query, ",")+1 {
			t.Fatalf("incomplete readiness assertion: %+v", check)
		}
	}
	prefix := []string{
		"SELECT fuel.module_ready()",
		"SELECT pantry.prepared_capture_ready()",
		"SELECT core.audit_ready()",
		"SELECT expenses.finance_ready(),core.finance_ready()",
		"SELECT core.financial_requirements_ready()",
	}
	if len(actual) < len(prefix) || !slices.Equal(actual[:len(prefix)], prefix) {
		t.Fatal("deep inspectors must start before the short tail")
	}
	slices.Sort(expected)
	slices.Sort(actual)
	if !slices.Equal(actual, expected) {
		t.Fatalf("readiness inventory changed: %v", actual)
	}
}

func TestInterrupted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"deadline", context.DeadlineExceeded, true},
		{"wrapped cancellation", fmt.Errorf("inspect audit contract: %w", context.Canceled), true},
		{"statement timeout", fmt.Errorf("inspect vehicle module contract: %w", &pgconn.PgError{Code: "57014"}), true},
		{"inspector answered false", errors.New("incomplete audit trigger contract"), false},
		{"missing inspector", fmt.Errorf("inspect audit contract: %w", &pgconn.PgError{Code: "42883"}), false},
		{"permission denied", fmt.Errorf("inspect audit contract: %w", &pgconn.PgError{Code: "42501"}), false},
		{"terminated session", fmt.Errorf("inspect audit contract: %w", &pgconn.PgError{Code: "57P01"}), false},
		{"no error", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Interrupted(tc.err); got != tc.want {
				t.Fatalf("Interrupted(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// errAnswerFalse makes a fake contract inspector answer false.
var errAnswerFalse = errors.New("answer false")

// fakeInspectors answers contract queries from answers; an unlisted query
// passes. Each query takes hold in bubble time.
type fakeInspectors struct {
	answers map[string]error
	hold    time.Duration
	mu      sync.Mutex
	asked   []string
	active  int
	most    int
}

func (f *fakeInspectors) query(ctx context.Context, sql string, dest ...any) error {
	f.mu.Lock()
	f.asked = append(f.asked, sql)
	f.active++
	f.most = max(f.most, f.active)
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}()
	select {
	case <-time.After(f.hold):
	case <-ctx.Done():
		return ctx.Err()
	}
	answer := f.answers[sql]
	if answer != nil && !errors.Is(answer, errAnswerFalse) {
		return answer
	}
	for _, target := range dest {
		ready, ok := target.(*bool)
		if !ok {
			return fmt.Errorf("unexpected scan target %T", target)
		}
		*ready = answer == nil
	}
	return nil
}

func TestInspectReadinessKeepsEveryInspectorCurrent(t *testing.T) {
	t.Parallel()
	checks := readinessChecks()
	position := func(t *testing.T, query string) int {
		t.Helper()
		i := slices.IndexFunc(checks, func(check readinessCheck) bool { return check.query == query })
		if i < 0 {
			t.Fatalf("no readiness check %q", query)
		}
		return i
	}
	const vehicle, audit, mealplan = "SELECT fuel.module_ready()", "SELECT core.audit_ready()", "SELECT mealplan.notification_ready()"
	statementTimeout := &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
	every := make([]string, 0, len(checks))
	for _, check := range checks {
		every = append(every, check.query)
	}
	slices.Sort(every)
	for _, tc := range []struct {
		name    string
		lanes   int
		answers map[string]error
		timeout time.Duration // zero keeps the caller's context open
		cancel  bool
		check   func(t *testing.T, err error, f *fakeInspectors)
	}{
		{name: "every inspector passes on three lanes", lanes: 3, check: func(t *testing.T, err error, f *fakeInspectors) {
			asked := slices.Sorted(slices.Values(f.asked))
			if err != nil || !slices.Equal(asked, every) || f.most != 3 {
				t.Fatalf("err=%v most=%d asked=%v", err, f.most, f.asked)
			}
		}},
		{name: "one lane runs one inspector at a time", lanes: 1, check: func(t *testing.T, err error, f *fakeInspectors) {
			if err != nil || len(f.asked) != len(checks) || f.most != 1 {
				t.Fatalf("err=%v most=%d asked=%d", err, f.most, len(f.asked))
			}
		}},
		{name: "an inspector answering false fails at once", lanes: 1, answers: map[string]error{audit: errAnswerFalse}, check: func(t *testing.T, err error, f *fakeInspectors) {
			if err == nil || err.Error() != checks[position(t, audit)].incomplete || Interrupted(err) {
				t.Fatalf("err=%v", err)
			}
			if len(f.asked) != position(t, audit)+1 {
				t.Fatalf("a failed inspection must stop, asked %d", len(f.asked))
			}
		}},
		{name: "a database error fails", lanes: 1, answers: map[string]error{audit: &pgconn.PgError{Code: "42883"}}, check: func(t *testing.T, err error, _ *fakeInspectors) {
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42883" || Interrupted(err) || !strings.HasPrefix(err.Error(), strings.TrimSuffix(checks[position(t, audit)].inspect, "%w")) {
				t.Fatalf("err=%v", err)
			}
		}},
		{name: "a canceled statement does not hide a later failure", lanes: 1, answers: map[string]error{vehicle: statementTimeout, mealplan: errAnswerFalse}, check: func(t *testing.T, err error, f *fakeInspectors) {
			if err == nil || err.Error() != checks[position(t, mealplan)].incomplete || Interrupted(err) || len(f.asked) != len(checks) {
				t.Fatalf("err=%v asked=%d", err, len(f.asked))
			}
		}},
		{name: "canceled statements alone only interrupt", lanes: 3, answers: map[string]error{vehicle: statementTimeout, audit: statementTimeout}, check: func(t *testing.T, err error, f *fakeInspectors) {
			var pgErr *pgconn.PgError
			if !Interrupted(err) || !errors.As(err, &pgErr) || pgErr.Code != "57014" || len(f.asked) != len(checks) {
				t.Fatalf("err=%v asked=%d", err, len(f.asked))
			}
		}},
		{name: "a canceled caller inspects nothing", lanes: 3, cancel: true, check: func(t *testing.T, err error, f *fakeInspectors) {
			if !errors.Is(err, context.Canceled) || len(f.asked) != 0 {
				t.Fatalf("err=%v asked=%d", err, len(f.asked))
			}
		}},
		{name: "the caller's deadline interrupts", lanes: 3, timeout: 500 * time.Millisecond, check: func(t *testing.T, err error, f *fakeInspectors) {
			if !errors.Is(err, context.DeadlineExceeded) || !Interrupted(err) || len(f.asked) != 3 {
				t.Fatalf("err=%v asked=%d", err, len(f.asked))
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := &fakeInspectors{answers: tc.answers, hold: time.Second}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.timeout > 0 {
					ctx, cancel = context.WithTimeout(ctx, tc.timeout)
					defer cancel()
				}
				if tc.cancel {
					cancel()
				}
				err := inspectReadiness(ctx, f.query, checks, tc.lanes)
				f.mu.Lock()
				defer f.mu.Unlock()
				tc.check(t, err, f)
			})
		})
	}
}
