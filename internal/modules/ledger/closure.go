package ledger

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/money"
)

// closureCheck blocks a closure while any of the user's accounts holds
// money: the salary account, wallets or payouts on their way.
type closureCheck struct{ db database.Querier }

func (c closureCheck) ClosureBlockers(ctx context.Context, userID uuid.UUID) ([]contracts.ClosureBlocker, error) {
	var held int64
	if err := database.FromContext(ctx, c.db).QueryRow(ctx,
		`SELECT COALESCE(sum(balance), 0) FROM ledger.accounts WHERE owner_id = $1`, userID).Scan(&held); err != nil {
		return nil, fmt.Errorf("money held for user: %w", err)
	}
	if held == 0 {
		return nil, nil
	}
	return []contracts.ClosureBlocker{{Code: contracts.BlockerMoneyLeft,
		Message: money.Kobo(held).String() + " is still held for you. Contact support to close an account that holds money."}}, nil
}
