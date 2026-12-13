package splits

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// failureText says why a payout failed, for the user.
var failureText = map[contracts.PayoutFailure]string{
	contracts.PayoutKYCRequired:      "your identity needs to be verified first",
	contracts.PayoutTransactionLimit: "it is over your limit for one transfer",
	contracts.PayoutDailyLimit:       "it would pass your daily transfer limit",
	contracts.PayoutRejected:         "Paystack refused it",
	contracts.PayoutProviderFailed:   "the bank couldn't complete it",
	contracts.PayoutReversed:         "the bank reversed it",
	contracts.PayoutNotSent:          "it couldn't reach the bank after several tries",
}

// noticeRun tells the user their salary was split and, when some rules
// asked for more than was left, which ones were skipped. Each is sent once
// per run.
func (s *Service) noticeRun(ctx context.Context, r Run) error {
	var pending int
	var short []string
	for _, it := range r.Items {
		switch {
		case it.Status == ItemPending:
			pending++
		case it.SkipReason != nil && *it.SkipReason == SkipInsufficientFunds:
			short = append(short, it.RuleName)
		}
	}
	if err := s.notifier.Notify(ctx, contracts.Notification{UserID: r.UserID, Type: contracts.NotifySplitExecuted,
		EventKey: r.ID.String(), Data: map[string]string{"base_kobo": kobo(r.Base),
			"allocated_kobo": kobo(r.ToWallets + r.ToBeneficiaries), "remainder_kobo": kobo(r.Remainder),
			"pending": strconv.Itoa(pending)}}); err != nil {
		return fmt.Errorf("notify split executed: %w", err)
	}
	if len(short) == 0 {
		return nil
	}
	if err := s.notifier.Notify(ctx, contracts.Notification{UserID: r.UserID, Type: contracts.NotifySplitInsufficientFunds,
		EventKey: r.ID.String(), Data: map[string]string{"base_kobo": kobo(r.Base), "rules": strings.Join(short, ", ")}}); err != nil {
		return fmt.Errorf("notify insufficient funds: %w", err)
	}
	return nil
}

// noticePaid sends the receipt for a beneficiary payout, once per item.
func (s *Service) noticePaid(ctx context.Context, r *Run, it *Item) error {
	if err := s.notifier.Notify(ctx, contracts.Notification{UserID: r.UserID, Type: contracts.NotifyDisbursementReceipt,
		EventKey: it.ID.String(), Data: map[string]string{"amount_kobo": kobo(it.Actual),
			"recipient": it.DestinationName}}); err != nil {
		return fmt.Errorf("notify payout receipt: %w", err)
	}
	return nil
}

// noticeFailed tells the user a payout didn't go through, once per item.
func (s *Service) noticeFailed(ctx context.Context, r *Run, it *Item, amount int64, reason contracts.PayoutFailure) error {
	why, ok := failureText[reason]
	if !ok {
		why = "it couldn't be completed"
	}
	if err := s.notifier.Notify(ctx, contracts.Notification{UserID: r.UserID, Type: contracts.NotifyTransferFailed,
		EventKey: it.ID.String(), Data: map[string]string{"amount_kobo": kobo(amount), "recipient": it.DestinationName,
			"reason": why}}); err != nil {
		return fmt.Errorf("notify payout failed: %w", err)
	}
	return nil
}

func kobo(n int64) string { return strconv.FormatInt(n, 10) }
