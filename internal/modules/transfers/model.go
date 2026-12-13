package transfers

import (
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

type Status string

const (
	// Waiting for the worker to send it.
	StatusQueued Status = "queued"
	// Handed to the provider, answer not yet recorded: it may have been sent.
	StatusSending Status = "sending"
	// The provider accepted it; its outcome arrives later.
	StatusSubmitted Status = "submitted"
	// No clear answer: verify with the provider before anything else.
	StatusUnknown    Status = "unknown"
	StatusSuccessful Status = "successful"
	// Nothing was sent; the money went back to the salary account.
	StatusFailed   Status = "failed"
	StatusReversed Status = "reversed"
)

// Transfer is one attempt to pay a split item's held money to its
// beneficiary. Each attempt has its own reference.
type Transfer struct {
	ID            uuid.UUID
	UserID        uuid.UUID
	RunID         uuid.UUID
	ItemID        uuid.UUID
	BeneficiaryID uuid.UUID
	RecipientCode string
	Amount        int64
	Reason        string
	Attempt       int
	Reference     string
	Status        Status
	TransferCode  *string
	FailureReason *contracts.PayoutFailure
	LastError     *string
	SentAt        *time.Time
	// When a sending, submitted or unknown transfer is next checked with
	// the provider; nil otherwise.
	NextCheckAt   *time.Time
	CheckAttempts int
	CreatedAt     time.Time
	UpdatedAt     time.Time
}
