package contracts

import (
	"context"

	"github.com/google/uuid"
)

// TransferSender sends money from the integration balance to a transfer
// recipient. ErrTransferRejected means the provider refused the transfer
// and nothing was sent; any other error leaves the outcome unknown until
// the transfer is verified, so it must never be sent again blindly.
type TransferSender interface {
	InitiateTransfer(ctx context.Context, in TransferInput) (TransferResult, error)
}

type TransferInput struct {
	// Reference is unique per attempt; the provider refuses a repeat.
	Reference string
	// RecipientCode is the provider's recipient, e.g. RCP_m7ljkv8leesep7p.
	RecipientCode string
	// Amount is kobo.
	Amount int64
	Reason string
}

// TransferVerifier asks the provider where a transfer is now.
type TransferVerifier interface {
	// VerifyTransfer returns the transfer with this reference, or
	// ErrTransferNotFound.
	VerifyTransfer(ctx context.Context, reference string) (TransferResult, error)
}

// TransferResult is a transfer as the provider reports it. An accepted
// transfer's outcome arrives later, by webhook or verification.
type TransferResult struct {
	Reference string
	// TransferCode is the provider's id, e.g. TRF_v5tip3zx8nna9o78.
	TransferCode string
	Status       string
	// Amount is kobo.
	Amount int64
}

// Final transfer statuses the provider reports. Any other status is still
// in progress.
const (
	TransferSucceeded = "success"
	TransferFailed    = "failed"
	TransferReversed  = "reversed"
)

var (
	ErrTransferRejected = NewError(ErrBusinessRule, "transfer_rejected",
		"the payment provider refused this transfer")
	ErrTransferNotFound = NewError(ErrNotFound, "transfer_not_found",
		"the payment provider has no transfer with this reference")
)

// PayoutFailure says why a beneficiary payout was not sent.
type PayoutFailure string

const (
	// The user is no longer allowed to send money.
	PayoutKYCRequired PayoutFailure = "kyc_required"
	// The payout is more than the user's per-transaction limit.
	PayoutTransactionLimit PayoutFailure = "transaction_limit"
	// The payout would take the user past their daily limit.
	PayoutDailyLimit PayoutFailure = "daily_limit"
	// The payment provider refused the transfer.
	PayoutRejected PayoutFailure = "rejected"
	// The provider accepted the transfer, then reported it failed.
	PayoutProviderFailed PayoutFailure = "provider_failed"
	// The provider reversed the transfer and returned the money.
	PayoutReversed PayoutFailure = "reversed"
)

// PayoutRequest asks for one split item's beneficiary money, already in the
// user's payout hold, to be sent.
type PayoutRequest struct {
	UserID        uuid.UUID
	RunID         uuid.UUID
	ItemID        uuid.UUID
	BeneficiaryID uuid.UUID
	RecipientCode string
	// Amount is kobo.
	Amount int64
	Reason string
}

// Payouts sends beneficiary payouts. Queue runs in the caller's unit of
// work, so a payout exists only once the split holding its money commits.
// Queueing an item that already has a live payout does nothing.
type Payouts interface {
	Queue(ctx context.Context, in PayoutRequest) error
}

// PayoutOutcomes settles split items as their payouts end, each in the
// caller's unit of work. Settling an item the same way twice does nothing.
type PayoutOutcomes interface {
	// PayoutSucceeded moves a pending item's held money out to the
	// beneficiary and marks the item successful.
	PayoutSucceeded(ctx context.Context, itemID uuid.UUID) error
	// PayoutFailed moves a pending item's held money back to the salary
	// account and marks the item failed.
	PayoutFailed(ctx context.Context, itemID uuid.UUID, reason PayoutFailure) error
	// PayoutReversed returns the item's money to the salary account, from
	// the payout hold if it was pending or from the payout if it was paid,
	// and marks the item failed as reversed.
	PayoutReversed(ctx context.Context, itemID uuid.UUID) error
}
