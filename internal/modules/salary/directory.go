package salary

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

// directory reads salary accounts and receipts across users for admin
// views.
type directory struct{ s *Service }

var _ contracts.SalaryDirectory = directory{}

func (d directory) AccountStatuses(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]contracts.SalaryAccountStatus, error) {
	rows, err := database.FromContext(ctx, d.s.store.db).Query(ctx,
		`SELECT user_id, status FROM salary.accounts WHERE user_id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("salary account statuses: %w", err)
	}
	defer rows.Close()
	out := make(map[uuid.UUID]contracts.SalaryAccountStatus, len(ids))
	for _, id := range ids {
		out[id] = contracts.SalaryAccountNotStarted
	}
	for rows.Next() {
		var id uuid.UUID
		var st contracts.SalaryAccountStatus
		if err := rows.Scan(&id, &st); err != nil {
			return nil, fmt.Errorf("salary account statuses: %w", err)
		}
		out[id] = st
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("salary account statuses: %w", err)
	}
	return out, nil
}

func (d directory) Received(ctx context.Context) (contracts.SalaryTotals, error) {
	var t contracts.SalaryTotals
	if err := database.FromContext(ctx, d.s.store.db).QueryRow(ctx,
		`SELECT COALESCE(sum(amount), 0), count(*) FROM salary.incomes`).Scan(&t.Amount, &t.Payments); err != nil {
		return contracts.SalaryTotals{}, fmt.Errorf("salary received: %w", err)
	}
	return t, nil
}
