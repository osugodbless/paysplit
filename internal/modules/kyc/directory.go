package kyc

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

var _ contracts.KYCDirectory = (*Service)(nil)

// Eligibilities reads every status in one query and each tier's limits
// once.
func (s *Service) Eligibilities(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]contracts.EligibilityStatus, error) {
	statuses, err := s.store.statuses(ctx, ids)
	if err != nil {
		return nil, err
	}
	byTier := map[int]contracts.EligibilityStatus{}
	out := make(map[uuid.UUID]contracts.EligibilityStatus, len(ids))
	for _, id := range ids {
		p := profile{UserID: id, Status: contracts.KYCNotStarted}
		if st, ok := statuses[id]; ok {
			p.Status = st
		}
		tier := tierOf(p)
		e, ok := byTier[tier]
		if !ok {
			if e, err = s.eligibility(ctx, p); err != nil {
				return nil, err
			}
			byTier[tier] = e
		}
		e.Status = p.Status
		out[id] = e
	}
	return out, nil
}

func (s *Service) CountApproved(ctx context.Context) (int, error) {
	return s.store.countApproved(ctx)
}

func (s *store) statuses(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]contracts.KYCStatus, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx,
		`SELECT user_id, status FROM kyc.profiles WHERE user_id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("kyc statuses: %w", err)
	}
	defer rows.Close()
	out := make(map[uuid.UUID]contracts.KYCStatus, len(ids))
	for rows.Next() {
		var id uuid.UUID
		var st contracts.KYCStatus
		if err := rows.Scan(&id, &st); err != nil {
			return nil, fmt.Errorf("kyc statuses: %w", err)
		}
		out[id] = st
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("kyc statuses: %w", err)
	}
	return out, nil
}

func (s *store) countApproved(ctx context.Context) (int, error) {
	var n int
	if err := database.FromContext(ctx, s.db).QueryRow(ctx,
		`SELECT count(*) FROM kyc.profiles WHERE status = 'approved'`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count approved: %w", err)
	}
	return n, nil
}
