package wallet

import (
	"context"
	"fmt"
	"math/bits"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	recentActivity      = 10
	defaultActivityPage = 20
	maxActivityPage     = 100
	fullProgress        = 10_000
)

// Detail is a wallet with its totals, target progress and recent activity,
// all read from the ledger.
func (s *Service) Detail(ctx context.Context, p contracts.Principal, id uuid.UUID) (contracts.WalletDetailResponse, error) {
	w, err := s.store.get(ctx, p.UserID, id, false)
	if err != nil {
		return contracts.WalletDetailResponse{}, err
	}
	t, err := s.ledger.Totals(ctx, w.LedgerAccountID)
	if err != nil {
		return contracts.WalletDetailResponse{}, fmt.Errorf("wallet totals: %w", err)
	}
	w.Balance = t.Balance
	out := contracts.WalletDetailResponse{
		WalletResponse: walletResponse(w),
		TotalAllocated: t.In - t.ReversalOut,
		TotalReturned:  t.Out - t.ReversalIn,
	}
	if w.TargetAmount != nil {
		out.TargetProgress = progress(w.Balance, *w.TargetAmount)
	}
	for _, src := range s.pending {
		n, err := src.PendingForWallet(ctx, p.UserID, id)
		if err != nil {
			return contracts.WalletDetailResponse{}, fmt.Errorf("wallet pending: %w", err)
		}
		out.PendingAmount += n
	}
	if s.rules != nil {
		if out.SplitRule, err = s.rules.RuleForWallet(ctx, p.UserID, id); err != nil {
			return contracts.WalletDetailResponse{}, fmt.Errorf("wallet split rule: %w", err)
		}
	}
	if out.RecentActivity, _, err = s.activity(ctx, w, nil, recentActivity); err != nil {
		return contracts.WalletDetailResponse{}, err
	}
	return out, nil
}

// Activity pages through a wallet's ledger entries, newest first.
func (s *Service) Activity(ctx context.Context, p contracts.Principal, id uuid.UUID, before *uuid.UUID, limit int) (contracts.WalletActivityResponse, error) {
	w, err := s.store.get(ctx, p.UserID, id, false)
	if err != nil {
		return contracts.WalletActivityResponse{}, err
	}
	items, next, err := s.activity(ctx, w, before, limit)
	return contracts.WalletActivityResponse{Activity: items, NextBefore: next}, err
}

func (s *Service) activity(ctx context.Context, w contracts.Wallet, before *uuid.UUID, limit int) ([]contracts.WalletActivity, *uuid.UUID, error) {
	// One extra entry says whether another page exists.
	entries, err := s.ledger.Entries(ctx, w.LedgerAccountID, before, limit+1)
	if err != nil {
		return nil, nil, fmt.Errorf("wallet activity: %w", err)
	}
	var next *uuid.UUID
	if len(entries) > limit {
		entries = entries[:limit]
		last := entries[limit-1].ID
		next = &last
	}
	out := make([]contracts.WalletActivity, len(entries))
	for i, e := range entries {
		out[i] = contracts.WalletActivity{ID: e.ID, Amount: e.Amount, BalanceAfter: e.Balance,
			Kind: e.JournalKind, Description: e.JournalDescription, CreatedAt: e.CreatedAt}
	}
	return out, next, nil
}

// AddPendingSource registers a module that holds money leaving a wallet.
func (s *Service) AddPendingSource(src contracts.WalletPendingSource) {
	s.pending = append(s.pending, src)
}

// SetRuleSource registers the module that links split rules to wallets.
func (s *Service) SetRuleSource(src contracts.WalletRuleSource) { s.rules = src }

// progress is balance over target in basis points, rounded down and capped
// at 100%. The product is taken in 128 bits so large kobo amounts can't
// overflow.
func progress(balance, target int64) *contracts.TargetProgress {
	if target <= 0 {
		return nil
	}
	if balance >= target {
		return &contracts.TargetProgress{ProgressBps: fullProgress, Reached: true}
	}
	if balance <= 0 {
		return &contracts.TargetProgress{Remaining: target}
	}
	hi, lo := bits.Mul64(uint64(balance), fullProgress)
	bps, _ := bits.Div64(hi, lo, uint64(target))
	return &contracts.TargetProgress{ProgressBps: int64(bps), Remaining: target - balance} //nolint:gosec // bps < 10000
}
