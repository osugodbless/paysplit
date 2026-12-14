package transfers

import (
	"context"
	"strconv"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// ClosureBlockers reports transfers that haven't settled yet: queued, being
// sent, or waiting for the provider's answer.
func (s *Service) ClosureBlockers(ctx context.Context, userID uuid.UUID) ([]contracts.ClosureBlocker, error) {
	n, err := s.store.pendingCount(ctx, userID)
	if err != nil || n == 0 {
		return nil, err
	}
	msg := "1 transfer to a beneficiary is still on its way."
	if n > 1 {
		msg = strconv.Itoa(n) + " transfers to beneficiaries are still on their way."
	}
	return []contracts.ClosureBlocker{{Code: contracts.BlockerTransfersPending, Message: msg}}, nil
}
