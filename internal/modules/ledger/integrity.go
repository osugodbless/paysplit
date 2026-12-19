package ledger

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

var _ contracts.ReconciliationCheck = integrity{}

// integrity checks the ledger after the fact: the database refuses an
// unbalanced journal or a changed entry when they are written, and this
// finds any that got past it, along with balances that drifted.
type integrity struct{ db database.Querier }

func (integrity) Name() string { return "ledger" }

// Check runs one query per kind; each sees a single snapshot, so a posting
// in flight can't make the ledger look inconsistent.
func (c integrity) Check(ctx context.Context) ([]contracts.ReconciliationFinding, error) {
	var out []contracts.ReconciliationFinding
	for _, q := range []struct {
		kind, entity, sql, detail string
	}{
		{contracts.FindingJournalUnbalanced, "ledger_journal", `
			SELECT j.id, 0::bigint, COALESCE(sum(e.amount), 0)::bigint, count(e.id)
			  FROM ledger.journals j LEFT JOIN ledger.entries e ON e.journal_id = j.id
			 GROUP BY j.id
			HAVING COALESCE(sum(e.amount), 0) <> 0 OR count(e.id) < 2
			 ORDER BY j.id`, "%[3]d entries sum to %[2]d, not 0"},
		{contracts.FindingBalanceDrift, "ledger_account", `
			SELECT a.id, COALESCE(sum(e.amount), 0)::bigint, a.balance, count(e.id)
			  FROM ledger.accounts a LEFT JOIN ledger.entries e ON e.account_id = a.id
			 GROUP BY a.id
			HAVING a.balance <> COALESCE(sum(e.amount), 0)
			 ORDER BY a.id`, "cached balance %[2]d, its %[3]d entries sum to %[1]d"},
		{contracts.FindingEntryBalanceDrift, "ledger_entry", `
			SELECT id, running, balance, 0::bigint FROM (
			    SELECT id, balance, sum(amount) OVER (PARTITION BY account_id ORDER BY created_at, id)::bigint AS running
			      FROM ledger.entries) e
			 WHERE running <> balance
			 ORDER BY id`, "recorded running balance %[2]d, entries up to it sum to %[1]d"},
	} {
		rows, err := database.FromContext(ctx, c.db).Query(ctx, q.sql)
		if err != nil {
			return nil, fmt.Errorf("ledger integrity %s: %w", q.kind, err)
		}
		found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (contracts.ReconciliationFinding, error) {
			var id uuid.UUID
			var expected, actual, n int64
			if err := row.Scan(&id, &expected, &actual, &n); err != nil {
				return contracts.ReconciliationFinding{}, err
			}
			return contracts.ReconciliationFinding{Kind: q.kind, EntityType: q.entity, EntityID: id, Expected: expected,
				Actual: actual, Detail: fmt.Sprintf(q.detail, expected, actual, n)}, nil
		})
		if err != nil {
			return nil, fmt.Errorf("ledger integrity %s: %w", q.kind, err)
		}
		out = append(out, found...)
	}
	return out, nil
}
