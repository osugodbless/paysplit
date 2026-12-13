package reporting

import (
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// row is one stored transaction.
type row struct {
	contracts.HistoryEntry
	ID        uuid.UUID
	UpdatedAt time.Time
}

func (r row) response() contracts.TransactionResponse {
	out := contracts.TransactionResponse{ID: r.ID, Type: r.Type, Status: r.Status, Amount: r.Amount, Reference: r.Reference,
		Description: r.Description, Source: r.SourceName, DestinationType: r.DestinationType, DestinationID: r.DestinationID,
		Destination: r.DestinationName, OccurredAt: r.OccurredAt, UpdatedAt: r.UpdatedAt}
	if r.Category != "" {
		out.Category = &r.Category
	}
	return out
}
