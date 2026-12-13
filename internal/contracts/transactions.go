package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type TransactionType string

const (
	TransactionSalaryReceived      TransactionType = "salary_received"
	TransactionWalletAllocation    TransactionType = "wallet_allocation"
	TransactionBeneficiaryTransfer TransactionType = "beneficiary_transfer"
)

type TransactionStatus string

const (
	TransactionPending    TransactionStatus = "pending"
	TransactionRetrying   TransactionStatus = "retrying"
	TransactionSuccessful TransactionStatus = "successful"
	TransactionFailed     TransactionStatus = "failed"
	TransactionReversed   TransactionStatus = "reversed"
)

// TransactionSource names what a history row reports. A source id has one
// row, however often it is recorded.
type TransactionSource string

const (
	SourceSalaryIncome TransactionSource = "salary_income"
	SourceSplitItem    TransactionSource = "split_item"
)

type TransactionDestination string

const (
	DestinationSalaryAccount TransactionDestination = "salary_account"
	DestinationWallet        TransactionDestination = "wallet"
	DestinationBeneficiary   TransactionDestination = "beneficiary"
)

// HistoryEntry is one money movement for the history.
type HistoryEntry struct {
	UserID   uuid.UUID
	Source   TransactionSource
	SourceID uuid.UUID
	Type     TransactionType
	Status   TransactionStatus
	// Amount is kobo, more than zero.
	Amount      int64
	Reference   string
	Description string
	// Category is the wallet's or beneficiary's; empty for salary.
	Category        string
	SourceName      string
	DestinationType TransactionDestination
	// DestinationID is nil for the salary account.
	DestinationID   *uuid.UUID
	DestinationName string
	OccurredAt      time.Time
}

// TransactionRecorder keeps the transaction history. Both methods join the
// unit of work in ctx, so a row commits with the movement it reports.
type TransactionRecorder interface {
	// Record adds e. Recording a source again changes nothing.
	Record(ctx context.Context, e HistoryEntry) error
	// Progress moves a source's row to status and, when reference isn't
	// empty, to a new reference. A source with no row is left alone.
	Progress(ctx context.Context, source TransactionSource, sourceID uuid.UUID, status TransactionStatus, reference string) error
}

// TransactionFilter narrows the history. Zero values don't filter.
type TransactionFilter struct {
	Type   TransactionType
	Status TransactionStatus
	// DestinationID is a wallet or beneficiary id.
	DestinationID *uuid.UUID
	// From and To bound occurred_at: From inclusive, To exclusive.
	From, To *time.Time
	// Search matches the reference or the description, ignoring case.
	Search string
	Before *uuid.UUID
	Limit  int
}

// TransactionResponse is one row of the history.
type TransactionResponse struct {
	ID     uuid.UUID         `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5f20"`
	Type   TransactionType   `json:"type" example:"beneficiary_transfer" enums:"salary_received,wallet_allocation,beneficiary_transfer"`
	Status TransactionStatus `json:"status" example:"successful" enums:"pending,retrying,successful,failed,reversed"`
	// Kobo: 2000000 is ₦20,000.00.
	Amount      int64  `json:"amount" example:"2000000"`
	Reference   string `json:"reference" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea1"`
	Description string `json:"description" example:"Transfer to Mum"`
	// Category of the wallet or beneficiary; null for salary.
	Category        *string                `json:"category" example:"family" extensions:"x-nullable"`
	Source          string                 `json:"source" example:"Salary account"`
	DestinationType TransactionDestination `json:"destination_type" example:"beneficiary" enums:"salary_account,wallet,beneficiary"`
	// DestinationID is the wallet or beneficiary; null for the salary account.
	DestinationID *uuid.UUID `json:"destination_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e90" extensions:"x-nullable"`
	Destination   string     `json:"destination" example:"Mum"`
	OccurredAt    time.Time  `json:"occurred_at" example:"2026-12-13T09:00:00Z"`
	UpdatedAt     time.Time  `json:"updated_at" example:"2026-12-13T09:00:05Z"`
}

// TransactionListResponse is one page of the history, newest first.
type TransactionListResponse struct {
	Transactions []TransactionResponse `json:"transactions"`
	// NextBefore fetches the next, older page; null on the last page.
	NextBefore *uuid.UUID `json:"next_before" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5f20" extensions:"x-nullable"`
}
