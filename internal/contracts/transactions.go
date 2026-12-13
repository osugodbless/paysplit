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
	// SplitRunID and RuleName name the split and rule it came from.
	SplitRunID *uuid.UUID
	RuleName   string
	// ProviderReference is Paystack's own id for it, when there is one.
	ProviderReference string
	Settlement
}

// Settlement names the ledger journal that moved a transaction's money and
// the account it credited, which a receipt is checked against. Both or
// neither.
type Settlement struct {
	JournalID       *uuid.UUID
	LedgerAccountID *uuid.UUID
}

// HistoryUpdate changes a recorded source. Empty fields are left as they
// are.
type HistoryUpdate struct {
	Source   TransactionSource
	SourceID uuid.UUID
	// Status moves the row forward: from pending or retrying to anything,
	// from successful only to reversed. An update that would move it any
	// other way changes nothing at all.
	Status            TransactionStatus
	Reference         string
	ProviderReference string
	// FailureReason says, for the user, why it failed and what happens next.
	FailureReason string
	Settlement
}

// TransactionRecorder keeps the transaction history. Both methods join the
// unit of work in ctx, so a row commits with the movement it reports.
type TransactionRecorder interface {
	// Record adds e. Recording a source again changes nothing.
	Record(ctx context.Context, e HistoryEntry) error
	// Progress applies u to its source's row. A source with no row is left
	// alone.
	Progress(ctx context.Context, u HistoryUpdate) error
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

// TransactionDetail is one transaction with everything known about it.
type TransactionDetail struct {
	TransactionResponse
	// SplitRunID is the split it came from; null for salary.
	SplitRunID *uuid.UUID `json:"split_run_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5f00" extensions:"x-nullable"`
	Rule       *string    `json:"rule" example:"Mum" extensions:"x-nullable"`
	// ProviderReference is Paystack's id: the transfer code or the payment id.
	ProviderReference *string `json:"provider_reference" example:"TRF_1ptvuv321ahaa7q" extensions:"x-nullable"`
	// FailureReason says why it failed and what happens next; null unless
	// failed or reversed.
	FailureReason *string `json:"failure_reason" example:"Paystack refused it. The money is back in your salary account." extensions:"x-nullable"`
	// Fee is kobo; PaySplit charges none.
	Fee              int64 `json:"fee" example:"0"`
	ReceiptAvailable bool  `json:"receipt_available" example:"true"`
}

// TransactionReceipt is the record of a successful transaction, checked
// against the ledger when issued.
type TransactionReceipt struct {
	TransactionID     uuid.UUID       `json:"transaction_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5f21"`
	Reference         string          `json:"reference" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea1"`
	ProviderReference *string         `json:"provider_reference" example:"TRF_1ptvuv321ahaa7q" extensions:"x-nullable"`
	Type              TransactionType `json:"type" example:"beneficiary_transfer" enums:"salary_received,wallet_allocation,beneficiary_transfer"`
	Description       string          `json:"description" example:"Transfer to Mum"`
	// Amount and Fee are kobo: 2000000 is ₦20,000.00.
	Amount      int64             `json:"amount" example:"2000000"`
	Fee         int64             `json:"fee" example:"0"`
	Status      TransactionStatus `json:"status" example:"successful" enums:"successful"`
	Source      string            `json:"source" example:"Salary account"`
	Destination string            `json:"destination" example:"Mum"`
	OccurredAt  time.Time         `json:"occurred_at" example:"2026-12-13T09:00:00Z"`
	// CompletedAt is when it became successful.
	CompletedAt time.Time `json:"completed_at" example:"2026-12-13T09:02:10Z"`
	// JournalID is the ledger journal the amount was checked against.
	JournalID uuid.UUID `json:"journal_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ec1"`
	IssuedAt  time.Time `json:"issued_at" example:"2026-12-13T10:00:00Z"`
}

var (
	ErrTransactionNotFound = NewError(ErrNotFound, "transaction_not_found", "transaction not found")
	ErrReceiptUnavailable  = NewError(ErrBusinessRule, "receipt_unavailable",
		"a receipt is available only for a successful transaction")
	ErrStatementTooLarge = NewError(ErrBusinessRule, "statement_too_large",
		"this period has more than 5,000 transactions; choose a shorter period")
)

// MaxStatementRows bounds the transactions one statement lists.
const MaxStatementRows = 5000

// MaxStatementDays bounds a statement's period, both days included.
const MaxStatementDays = 366
