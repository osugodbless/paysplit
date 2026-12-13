package transfers

import (
	"context"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// LatestPayouts maps each item that has a payout to its newest attempt.
func (s *Service) LatestPayouts(ctx context.Context, itemIDs []uuid.UUID) (map[uuid.UUID]contracts.PayoutStatus, error) {
	out := map[uuid.UUID]contracts.PayoutStatus{}
	if len(itemIDs) == 0 {
		return out, nil
	}
	ts, err := s.store.latestAttempts(ctx, itemIDs)
	if err != nil {
		return nil, err
	}
	for _, t := range ts {
		out[t.ItemID] = contracts.PayoutStatus{TransferID: t.ID, Status: string(t.Status), Attempt: t.Attempt,
			Reference: t.Reference, UpdatedAt: t.UpdatedAt.UTC()}
	}
	return out, nil
}
