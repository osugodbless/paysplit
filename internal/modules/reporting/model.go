package reporting

import (
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// row is one stored transaction.
type row struct {
	contracts.HistoryEntry
	ID            uuid.UUID
	FailureReason string
	UpdatedAt     time.Time
}

func (r row) response() contracts.TransactionResponse {
	return contracts.TransactionResponse{ID: r.ID, Type: r.Type, Status: r.Status, Amount: r.Amount, Reference: r.Reference,
		Description: r.Description, Category: optional(r.Category), Source: r.SourceName, DestinationType: r.DestinationType,
		DestinationID: r.DestinationID, Destination: r.DestinationName, OccurredAt: r.OccurredAt, UpdatedAt: r.UpdatedAt}
}

func (r row) detail() contracts.TransactionDetail {
	return contracts.TransactionDetail{TransactionResponse: r.response(), SplitRunID: r.SplitRunID, Rule: optional(r.RuleName),
		ProviderReference: optional(r.ProviderReference), FailureReason: optional(r.FailureReason),
		ReceiptAvailable: r.Status == contracts.TransactionSuccessful && r.JournalID != nil}
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
