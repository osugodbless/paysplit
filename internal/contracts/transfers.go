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
	// No attempt reached the provider, after every retry.
	PayoutNotSent PayoutFailure = "not_sent"
)

// PayoutRequest asks for one split item's beneficiary money, already in the
// user's payout hold, to be sent.
type PayoutRequest struct {
	UserID        uuid.UUID
	RunID         uuid.UUID
	ItemID        uuid.UUID
	BeneficiaryID uuid.UUID
	// BeneficiaryName, Category and RuleName are shown in the transaction
	// history.
	BeneficiaryName string
	Category        string
	RuleName        string
	RecipientCode   string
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

// TransferMismatch is a transfer the provider reports differently from
// PaySplit's record. Kind is amount or status.
type TransferMismatch struct {
	TransferID     uuid.UUID `json:"transfer_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea1"`
	Kind           string    `json:"kind" example:"status" enums:"amount,status"`
	LocalStatus    string    `json:"local_status" example:"successful"`
	ProviderStatus string    `json:"provider_status" example:"failed"`
	// Kobo: 500000 is ₦5,000.00.
	LocalAmount int64 `json:"local_amount" example:"500000"`
	// Kobo; null when the provider didn't report the transfer.
	ProviderAmount *int64 `json:"provider_amount" example:"500000"`
}

// ReconcileResponse is what one reconciling pass over the transfers whose
// outcome was due a check found.
type ReconcileResponse struct {
	// Transfers checked with the provider.
	Checked int `json:"checked" example:"4"`
	// Settled as paid, failed or reversed.
	Settled int `json:"settled" example:"2"`
	// Still in progress at the provider; checked again later.
	Waiting int `json:"waiting" example:"1"`
	// Never reached the provider; sent again under a new reference.
	Retried int `json:"retried" example:"1"`
	// Never reached the provider after every retry; the money went back to
	// the salary account.
	Released int `json:"released" example:"0"`
	// Not answered this time (the provider was unreachable); checked again later.
	Errors     int                `json:"errors" example:"0"`
	Mismatches []TransferMismatch `json:"mismatches"`
}
