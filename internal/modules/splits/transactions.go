package splits

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// recordAllocations adds each wallet the run paid to the transaction
// history. Beneficiary shares are recorded by their transfers.
func (s *Service) recordAllocations(ctx context.Context, r Run) error {
	for _, it := range r.Items {
		if it.DestinationType != contracts.RuleToWallet || it.Status != ItemSuccessful || it.Actual <= 0 {
			continue
		}
		dest, run, acct := it.DestinationID, r.ID, it.walletAccount
		if err := s.history.Record(ctx, contracts.HistoryEntry{UserID: r.UserID, Source: contracts.SourceSplitItem,
			SourceID: it.ID, Type: contracts.TransactionWalletAllocation, Status: contracts.TransactionSuccessful,
			Amount: it.Actual, Reference: it.ID.String(), Description: "Split to " + it.DestinationName + " by rule " + it.RuleName,
			Category: it.category, SourceName: "Salary account", DestinationType: contracts.DestinationWallet,
			DestinationID: &dest, DestinationName: it.DestinationName, OccurredAt: r.CreatedAt, SplitRunID: &run,
			RuleName: it.RuleName, Settlement: contracts.Settlement{JournalID: r.JournalID, LedgerAccountID: &acct}}); err != nil {
			return fmt.Errorf("record wallet allocation: %w", err)
		}
	}
	return nil
}

// settleHistory marks a beneficiary item's transaction paid by journal,
// which credited account.
func (s *Service) settleHistory(ctx context.Context, it *Item, journal, account uuid.UUID) error {
	if err := s.history.Progress(ctx, contracts.HistoryUpdate{Source: contracts.SourceSplitItem, SourceID: it.ID,
		Status:     contracts.TransactionSuccessful,
		Settlement: contracts.Settlement{JournalID: &journal, LedgerAccountID: &account}}); err != nil {
		return fmt.Errorf("settle transaction: %w", err)
	}
	return nil
}

// failHistory marks a beneficiary item's transaction failed or reversed,
// saying why and that the money is back.
func (s *Service) failHistory(ctx context.Context, it *Item, reason contracts.PayoutFailure) error {
	status := contracts.TransactionFailed
	if reason == contracts.PayoutReversed {
		status = contracts.TransactionReversed
	}
	if err := s.history.Progress(ctx, contracts.HistoryUpdate{Source: contracts.SourceSplitItem, SourceID: it.ID,
		Status: status, FailureReason: failureMessage(reason)}); err != nil {
		return fmt.Errorf("fail transaction: %w", err)
	}
	return nil
}

// failureMessage says why a payout failed and what happens next.
func failureMessage(reason contracts.PayoutFailure) string {
	why, ok := failureText[reason]
	if !ok {
		why = "it couldn't be completed"
	}
	next := " The money is back in your salary account."
	if reason == contracts.PayoutKYCRequired {
		next += " Verify your identity before your next split."
	}
	return strings.ToUpper(why[:1]) + why[1:] + "." + next
}
