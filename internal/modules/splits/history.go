package splits

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	defaultHistoryPage = 20
	maxHistoryPage     = 100
)

// History returns a page of the user's runs, newest first.
func (s *Service) History(ctx context.Context, userID uuid.UUID, before *uuid.UUID, limit int) (contracts.SplitRunListResponse, error) {
	// One extra run says whether another page exists.
	rs, err := s.store.userRuns(ctx, userID, before, limit+1)
	if err != nil {
		return contracts.SplitRunListResponse{}, err
	}
	out := contracts.SplitRunListResponse{Runs: make([]contracts.SplitRunSummary, 0, min(len(rs), limit))}
	if len(rs) > limit {
		rs = rs[:limit]
		out.NextBefore = &rs[limit-1].ID
	}
	for _, r := range rs {
		out.Runs = append(out.Runs, r.contract())
	}
	return out, nil
}

func (r runSummary) contract() contracts.SplitRunSummary {
	return contracts.SplitRunSummary{ID: r.ID, IncomeID: r.IncomeID, Trigger: string(r.Trigger),
		Status: string(r.Status), Base: r.Base, Available: r.Available, ToWallets: r.ToWallets,
		ToBeneficiaries: r.ToBeneficiaries, Remainder: r.Remainder, CreatedAt: r.CreatedAt.UTC(),
		UpdatedAt: r.UpdatedAt.UTC(), Counts: contracts.SplitItemCounts{Successful: r.successful, Pending: r.pending,
			Failed: r.failed, Skipped: r.skipped}}
}

// RunsForIncomes maps each income that was split to its run.
func (s *Service) RunsForIncomes(ctx context.Context, incomeIDs []uuid.UUID) (map[uuid.UUID]contracts.SplitRunSummary, error) {
	rs, err := s.store.incomeRuns(ctx, incomeIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]contracts.SplitRunSummary, len(rs))
	for _, r := range rs {
		out[r.IncomeID] = r.contract()
	}
	return out, nil
}

// RunForIncome returns the income's run with every rule as it ran, or nil
// if it hasn't been split.
func (s *Service) RunForIncome(ctx context.Context, incomeID uuid.UUID) (*contracts.SplitRunResponse, error) {
	r, err := s.store.runByIncome(ctx, incomeID)
	if err != nil || r == nil {
		return nil, err
	}
	out, err := s.response(ctx, *r)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Detail returns one of the user's runs with every rule as it ran and each
// beneficiary payout's latest attempt.
func (s *Service) Detail(ctx context.Context, userID, id uuid.UUID) (contracts.SplitRunResponse, error) {
	r, err := s.store.userRun(ctx, userID, id)
	if err != nil {
		return contracts.SplitRunResponse{}, err
	}
	if r == nil {
		return contracts.SplitRunResponse{}, contracts.ErrSplitRunNotFound
	}
	return s.response(ctx, *r)
}

func (s *Service) response(ctx context.Context, r Run) (contracts.SplitRunResponse, error) {
	var paid []uuid.UUID
	for _, it := range r.Items {
		if it.DestinationType == contracts.RuleToBeneficiary && it.Status != ItemSkipped {
			paid = append(paid, it.ID)
		}
	}
	payouts := map[uuid.UUID]contracts.PayoutStatus{}
	if len(paid) > 0 {
		var err error
		if payouts, err = s.statuses.LatestPayouts(ctx, paid); err != nil {
			return contracts.SplitRunResponse{}, fmt.Errorf("payout statuses: %w", err)
		}
	}
	out := contracts.SplitRunResponse{ID: r.ID, IncomeID: r.IncomeID, Trigger: string(r.Trigger), Status: string(r.Status),
		Base: r.Base, Available: r.Available, ToWallets: r.ToWallets, ToBeneficiaries: r.ToBeneficiaries,
		Remainder: r.Remainder, CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(),
		Items: make([]contracts.SplitItemResponse, len(r.Items))}
	for i, it := range r.Items {
		item := contracts.SplitItemResponse{ID: it.ID, Position: it.Position, RuleID: it.RuleID, RuleName: it.RuleName,
			DestinationType: it.DestinationType, DestinationID: it.DestinationID, DestinationName: it.DestinationName,
			Method: it.Method, Amount: it.Amount, BasisPoints: it.BasisPoints, Priority: it.Priority,
			Requested: it.Requested, Available: it.Available, Actual: it.Actual, Status: string(it.Status),
			FailureReason: it.FailureReason}
		if it.SkipReason != nil {
			item.SkipReason = new(string(*it.SkipReason))
		}
		if p, ok := payouts[it.ID]; ok {
			item.Transfer = &p
		}
		switch it.Status {
		case ItemSuccessful:
			out.Counts.Successful++
		case ItemPending:
			out.Counts.Pending++
		case ItemFailed:
			out.Counts.Failed++
		case ItemSkipped:
			out.Counts.Skipped++
		}
		out.Items[i] = item
	}
	return out, nil
}
