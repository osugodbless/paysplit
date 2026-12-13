package splits

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const releaseKind = "payout_release"

// PayoutFailed returns a pending item's held money to the salary account,
// marks the item failed and moves the run's totals and status with it. An
// item already failed is left as it is.
func (s *Service) PayoutFailed(ctx context.Context, itemID uuid.UUID, reason contracts.PayoutFailure) error {
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		r, err := s.store.lockRunOfItem(ctx, itemID)
		if err != nil {
			return err
		}
		if r == nil {
			return fmt.Errorf("split item %s not found", itemID)
		}
		i := slices.IndexFunc(r.Items, func(it Item) bool { return it.ID == itemID })
		it := &r.Items[i]
		switch it.Status {
		case ItemFailed:
			return nil
		case ItemPending:
		default:
			return fmt.Errorf("split item %s is %s, not pending", itemID, it.Status)
		}
		in, err := s.incomes.LockIncome(ctx, r.UserID, r.IncomeID)
		if err != nil {
			return err
		}
		hold, err := s.store.holdAccount(ctx, r.UserID)
		if err != nil {
			return err
		}
		if hold == uuid.Nil {
			return fmt.Errorf("user %s has no payout hold account", r.UserID)
		}
		amount := it.Actual
		if _, err := s.ledger.Post(ctx, contracts.PostJournal{Reference: "payout-failed:" + itemID.String(), Kind: releaseKind,
			Description: "Beneficiary payout returned", Metadata: map[string]string{
				"run_id": r.ID.String(), "item_id": itemID.String(), "reason": string(reason)},
			Entries: []contracts.PostEntry{{AccountID: hold, Amount: -amount}, {AccountID: in.SalaryLedgerAccountID, Amount: amount}}}); err != nil {
			return fmt.Errorf("return payout to salary: %w", err)
		}
		now := s.now()
		it.Status, it.Actual, it.FailureReason, it.UpdatedAt = ItemFailed, 0, &reason, now
		r.ToBeneficiaries -= amount
		r.Remainder += amount
		r.Status, r.UpdatedAt = rollUp(r.Items), now
		if err := s.store.failItem(ctx, *it); err != nil {
			return err
		}
		return s.store.updateRun(ctx, *r)
	})
	if err != nil {
		return fmt.Errorf("split payout failed: %w", err)
	}
	return nil
}
