package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// SalaryAccountStatus is where a user's salary account stands.
type SalaryAccountStatus string

const (
	SalaryAccountNotStarted SalaryAccountStatus = "not_started"
	SalaryAccountPending    SalaryAccountStatus = "pending"
	SalaryAccountActive     SalaryAccountStatus = "active"
	SalaryAccountFailed     SalaryAccountStatus = "failed"
	// SalaryAccountClosed is kept for the records once the user's account
	// closes; it takes no more pay-ins.
	SalaryAccountClosed SalaryAccountStatus = "closed"
)

// KYCApprovalListener hears that a user was approved, after the approval
// commits. It handles its own errors: approval has already happened.
type KYCApprovalListener interface {
	OnKYCApproved(ctx context.Context, userID uuid.UUID)
}

// SalaryAccountResponse is the user's salary account, to share with their
// employer once active.
type SalaryAccountResponse struct {
	Status SalaryAccountStatus `json:"status" example:"active" enums:"not_started,pending,active,failed,closed"`
	// The account details are null until the account is active.
	AccountNumber *string `json:"account_number" example:"1238602319" extensions:"x-nullable"`
	AccountName   *string `json:"account_name" example:"TEST-MANAGED-ACCOUNT" extensions:"x-nullable"`
	BankName      *string `json:"bank_name" example:"Test Bank" extensions:"x-nullable"`
	// Balance is kobo: 50000000 is ₦500,000.00. 0 until active.
	Balance int64 `json:"balance" example:"50000000"`
	// Reason says why the last attempt failed.
	Reason    string       `json:"reason" example:""`
	NextStep  *KYCNextStep `json:"next_step" extensions:"x-nullable"`
	UpdatedAt *time.Time   `json:"updated_at" example:"2026-12-12T09:00:00Z" extensions:"x-nullable"`
}

// SalaryAccounts lets other modules read a user's salary account and the
// incomes recorded on it.
type SalaryAccounts interface {
	Account(ctx context.Context, userID uuid.UUID) (SalaryAccountResponse, error)
	// IncomeByReference returns the income recorded for a provider
	// reference, or nil when none is.
	IncomeByReference(ctx context.Context, reference string) (*SalaryIncome, error)
}

// SalaryIncome is a confirmed pay-in, credited to the salary account.
type SalaryIncome struct {
	ID     uuid.UUID `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea0"`
	UserID uuid.UUID `json:"user_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e60"`
	// Kobo: 50000000 is ₦500,000.00.
	Amount    int64     `json:"amount" example:"50000000"`
	Reference string    `json:"reference" example:"payin-0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5eb0"`
	PaidAt    time.Time `json:"paid_at" example:"2026-12-12T09:00:05Z"`
	// The ledger journal that credited the salary account.
	JournalID  uuid.UUID `json:"journal_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ec0"`
	RecordedAt time.Time `json:"recorded_at" example:"2026-12-12T09:00:06Z"`
}

// IncomeListener hears about each new income after it commits. It handles
// its own errors: the income is already recorded.
type IncomeListener interface {
	OnIncomeReceived(ctx context.Context, in SalaryIncome)
}

// SplitIncome is an income as a split run takes it.
type SplitIncome struct {
	Income SalaryIncome
	// The salary ledger account the income was credited to.
	SalaryLedgerAccountID uuid.UUID
	// A split run has already taken it.
	Split bool
}

// SalaryIncomes lets a split run take an income inside its unit of work.
type SalaryIncomes interface {
	// LockIncome returns the user's income, locked until the unit of work
	// ends, or ErrSalaryIncomeNotFound.
	LockIncome(ctx context.Context, userID, incomeID uuid.UUID) (SplitIncome, error)
	// MarkSplit records that a split run took the income, or returns
	// ErrIncomeAlreadySplit if one already had.
	MarkSplit(ctx context.Context, incomeID uuid.UUID) error
	UnsplitIncomeSource
}

// UnsplitIncomeSource reads the incomes no split run has taken.
type UnsplitIncomeSource interface {
	// UnsplitIncomes returns up to limit of the user's incomes no split run
	// has taken, oldest paid first.
	UnsplitIncomes(ctx context.Context, userID uuid.UUID, limit int) ([]SplitIncome, error)
}

var (
	ErrSalaryIncomeNotFound = NewError(ErrNotFound, "salary_income_not_found", "salary payment not found")
	ErrIncomeAlreadySplit   = NewError(ErrConflict, "income_already_split", "this salary payment was already split")
)

// SalaryDirectory gives admin views salary accounts and receipts across
// users.
type SalaryDirectory interface {
	// AccountStatuses returns a status for every id; a user with no
	// account is not_started.
	AccountStatuses(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]SalaryAccountStatus, error)
	// Received totals every confirmed salary receipt on the platform.
	Received(ctx context.Context) (SalaryTotals, error)
}

type SalaryTotals struct {
	// Kobo.
	Amount   int64
	Payments int
}

// SalaryIncomeDirectory gives admin views every confirmed salary receipt.
type SalaryIncomeDirectory interface {
	// ListIncomes returns receipts newest first, after Before when set.
	ListIncomes(ctx context.Context, q IncomeQuery) ([]IncomeRecord, error)
	// Income returns ErrSalaryIncomeNotFound for an unknown id.
	Income(ctx context.Context, id uuid.UUID) (IncomeRecord, error)
}

// IncomeQuery narrows the receipts. Zero values don't filter.
type IncomeQuery struct {
	UserID *uuid.UUID
	// From and To bound paid_at: From inclusive, To exclusive.
	From, To *time.Time
	// SplitStatus is unsplit or split.
	SplitStatus string
	// Search matches part of the provider reference, ignoring case.
	Search string
	Before *uuid.UUID
	Limit  int
}

// Split statuses of a salary receipt.
const (
	IncomeUnsplit = "unsplit"
	IncomeSplit   = "split"
)

// IncomeRecord is one confirmed salary receipt.
type IncomeRecord struct {
	ID     uuid.UUID
	UserID uuid.UUID
	// Kobo.
	Amount    int64
	Reference string
	// ProviderTransactionID is Paystack's id for the payment.
	ProviderTransactionID int64
	Channel               string
	PaidAt                time.Time
	RecordedAt            time.Time
	SplitStatus           string
}
