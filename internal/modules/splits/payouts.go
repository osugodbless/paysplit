package splits

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	releaseKind  = "payout_release"
	settledKind  = "payout_settled"
	reversalKind = "payout_reversal"
)

// PayoutSucceeded moves a pending item's held money to the external payout
// account and marks the item paid. An item already paid is left as it is.
func (s *Service) PayoutSucceeded(ctx context.Context, itemID uuid.UUID) error {
	return s.settle(ctx, itemID, "split payout succeeded", func(ctx context.Context, r *Run, it *Item) error {
		switch it.Status {
		case ItemSuccessful:
			return nil
		case ItemPending:
		default:
			return fmt.Errorf("split item %s is %s, so it can't be paid", itemID, it.Status)
		}
		hold, err := s.holdOf(ctx, r.UserID)
		if err != nil {
			return err
		}
		out, err := s.ledger.SystemAccount(ctx, contracts.AccountExternalPayout)
		if err != nil {
			return fmt.Errorf("external payout account: %w", err)
		}
		j, err := s.ledger.Post(ctx, contracts.PostJournal{Reference: "payout-paid:" + itemID.String(), Kind: settledKind,
			Description: "Beneficiary payout sent", Metadata: map[string]string{"run_id": r.ID.String(), "item_id": itemID.String()},
			Entries: []contracts.PostEntry{{AccountID: hold, Amount: -it.Actual}, {AccountID: out.ID, Amount: it.Actual}}})
		if err != nil {
			return fmt.Errorf("pay out held money: %w", err)
		}
		if err := s.save(ctx, r, it, ItemSuccessful, nil); err != nil {
			return err
		}
		if err := s.settleHistory(ctx, it, j.ID, out.ID); err != nil {
			return err
		}
		return s.noticePaid(ctx, r, it)
	})
}

// PayoutFailed returns a pending item's held money to the salary account,
// marks the item failed and moves the run's totals and status with it. An
// item already failed is left as it is.
func (s *Service) PayoutFailed(ctx context.Context, itemID uuid.UUID, reason contracts.PayoutFailure) error {
	return s.settle(ctx, itemID, "split payout failed", func(ctx context.Context, r *Run, it *Item) error {
		switch it.Status {
		case ItemFailed:
			return nil
		case ItemPending:
		default:
			return fmt.Errorf("split item %s is %s, not pending", itemID, it.Status)
		}
		hold, err := s.holdOf(ctx, r.UserID)
		if err != nil {
			return err
		}
		return s.returnToSalary(ctx, r, it, hold, "payout-failed:", releaseKind, "Beneficiary payout returned", reason)
	})
}

// PayoutReversed returns an item's money to the salary account: from the
// payout hold while it was pending, from the external payout account once
// it was paid. An item already failed is left as it is.
func (s *Service) PayoutReversed(ctx context.Context, itemID uuid.UUID) error {
	return s.settle(ctx, itemID, "split payout reversed", func(ctx context.Context, r *Run, it *Item) error {
		var from uuid.UUID
		switch it.Status {
		case ItemFailed:
			return nil
		case ItemPending:
			hold, err := s.holdOf(ctx, r.UserID)
			if err != nil {
				return err
			}
			from = hold
		case ItemSuccessful:
			if it.DestinationType != contracts.RuleToBeneficiary {
				return fmt.Errorf("split item %s pays a wallet, so it can't be reversed", itemID)
			}
			out, err := s.ledger.SystemAccount(ctx, contracts.AccountExternalPayout)
			if err != nil {
				return fmt.Errorf("external payout account: %w", err)
			}
			from = out.ID
		default:
			return fmt.Errorf("split item %s is %s, so it can't be reversed", itemID, it.Status)
		}
		return s.returnToSalary(ctx, r, it, from, "payout-reversed:", reversalKind, "Beneficiary payout reversed",
			contracts.PayoutReversed)
	})
}

// settle runs fn on the item and its run, the run locked, in a unit of work.
func (s *Service) settle(ctx context.Context, itemID uuid.UUID, what string,
	fn func(ctx context.Context, r *Run, it *Item) error) error {
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		r, err := s.store.lockRunOfItem(ctx, itemID)
		if err != nil {
			return err
		}
		if r == nil {
			return fmt.Errorf("split item %s not found", itemID)
		}
		i := slices.IndexFunc(r.Items, func(it Item) bool { return it.ID == itemID })
		return fn(ctx, r, &r.Items[i])
	})
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// returnToSalary moves the item's money from an account back to the salary
// account and marks the item failed.
func (s *Service) returnToSalary(ctx context.Context, r *Run, it *Item, from uuid.UUID, refPrefix, kind, description string,
	reason contracts.PayoutFailure) error {
	in, err := s.incomes.LockIncome(ctx, r.UserID, r.IncomeID)
	if err != nil {
		return err
	}
	amount := it.Actual
	if _, err := s.ledger.Post(ctx, contracts.PostJournal{Reference: refPrefix + it.ID.String(), Kind: kind,
		Description: description, Metadata: map[string]string{
			"run_id": r.ID.String(), "item_id": it.ID.String(), "reason": string(reason)},
		Entries: []contracts.PostEntry{{AccountID: from, Amount: -amount}, {AccountID: in.SalaryLedgerAccountID, Amount: amount}}}); err != nil {
		return fmt.Errorf("return payout to salary: %w", err)
	}
	r.ToBeneficiaries -= amount
	r.Remainder += amount
	it.Actual = 0
	if err := s.save(ctx, r, it, ItemFailed, &reason); err != nil {
		return err
	}
	if err := s.failHistory(ctx, it, reason); err != nil {
		return err
	}
	return s.noticeFailed(ctx, r, it, amount, reason)
}

// save moves the item to status and stores it with its run's new status.
func (s *Service) save(ctx context.Context, r *Run, it *Item, status ItemStatus, reason *contracts.PayoutFailure) error {
	from, now := it.Status, s.now()
	it.Status, it.FailureReason, it.UpdatedAt = status, reason, now
	r.Status, r.UpdatedAt = rollUp(r.Items), now
	if err := s.store.updateItem(ctx, *it, from); err != nil {
		return err
	}
	return s.store.updateRun(ctx, *r)
}

func (s *Service) holdOf(ctx context.Context, userID uuid.UUID) (uuid.UUID, error) {
	hold, err := s.store.holdAccount(ctx, userID)
	if err != nil {
		return uuid.Nil, err
	}
	if hold == uuid.Nil {
		return uuid.Nil, fmt.Errorf("user %s has no payout hold account", userID)
	}
	return hold, nil
}
