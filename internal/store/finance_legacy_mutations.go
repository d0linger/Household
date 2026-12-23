package store

import (
	"context"

	"household/internal/auth"
	"household/internal/value"

	"github.com/jackc/pgx/v5"
)

func financeMutationRefs(kind string, data Record) []FinanceResourceRef {
	refs := make([]FinanceResourceRef, 0, 8)
	for key, target := range map[string]string{
		"entry_id": "entries", "account_id": "accounts", "reverses_entry_id": "entries",
		"replaces_entry_id": "entries", "original_entry_id": "entries", "event_id": "cash_events",
		"reverses_event_id": "cash_events", "movement_id": "account_movements", "goal_id": "savings_goals",
		"template_id": "recurring_templates", "reconciliation_id": "reconciliations", "review_id": "receipt_reviews",
		"capture_job_id": "capture", "attachment_id": "attachment",
	} {
		if rid := String(data[key]); rid != "" && (target != kind || rid != String(data["id"])) {
			refs = append(refs, FinanceResourceRef{Kind: target, ID: rid})
		}
	}
	return refs
}

func prepareLegacyFinanceMutation(ctx context.Context, tx pgx.Tx, id auth.Identity, kind, rid string, data Record) (string, financialScope, error) {
	scope, err := readFinancialScope(ctx, tx, id)
	if err != nil {
		return "", financialScope{}, err
	}
	origin, refs := financeOriginFor(ctx, financeMutationRefs(kind, data))
	operation, err := prepareFinanceOrigin(ctx, tx, id, scope, kind, rid, origin, refs)
	return operation, scope, err
}

// legacyReversalReason is the stored reason of reversals made through the
// legacy "Ausgleichsbuchung erstellen" entry action.
const legacyReversalReason = "Ausgleichsbuchung"

// financeLegacyReverse routes the legacy entry reversal through the guarded
// finance reversal. Like a workspace reversal it negates the payment's account
// movement, the person split and the original money, records the reversal
// relation, refuses while refunds still count against the entry, and is dated
// on the household's civil day. It returns the posted reversal row.
func financeLegacyReverse(ctx context.Context, tx pgx.Tx, id auth.Identity, rid string, version int64) ([]byte, error) {
	scope, err := readFinancialScope(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	var today string
	if err = tx.QueryRow(ctx, `SELECT (transaction_timestamp() AT TIME ZONE timezone)::date::text FROM core.households WHERE id=$1`,
		id.HouseholdID).Scan(&today); err != nil {
		return nil, err
	}
	newID := value.UUID()
	if _, err = financeReverseCommand(ctx, tx, id, scope, newID, rid, version, today, legacyReversalReason); err != nil {
		return nil, err
	}
	var raw []byte
	err = tx.QueryRow(ctx, "SELECT to_jsonb(t) FROM expenses.entries t WHERE household_id=$1 AND id=$2", id.HouseholdID, newID).Scan(&raw)
	return raw, err
}
