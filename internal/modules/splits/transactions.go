package splits

import (
	"context"
	"fmt"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// recordAllocations adds each wallet the run paid to the transaction
// history. Beneficiary shares are recorded by their transfers.
func (s *Service) recordAllocations(ctx context.Context, r Run) error {
	for _, it := range r.Items {
		if it.DestinationType != contracts.RuleToWallet || it.Status != ItemSuccessful || it.Actual <= 0 {
			continue
		}
		dest := it.DestinationID
		if err := s.history.Record(ctx, contracts.HistoryEntry{UserID: r.UserID, Source: contracts.SourceSplitItem,
			SourceID: it.ID, Type: contracts.TransactionWalletAllocation, Status: contracts.TransactionSuccessful,
			Amount: it.Actual, Reference: it.ID.String(), Description: "Split to " + it.DestinationName + " by rule " + it.RuleName,
			Category: it.category, SourceName: "Salary account", DestinationType: contracts.DestinationWallet,
			DestinationID: &dest, DestinationName: it.DestinationName, OccurredAt: r.CreatedAt}); err != nil {
			return fmt.Errorf("record wallet allocation: %w", err)
		}
	}
	return nil
}
