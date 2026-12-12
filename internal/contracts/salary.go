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
)

// KYCApprovalListener hears that a user was approved, after the approval
// commits. It handles its own errors: approval has already happened.
type KYCApprovalListener interface {
	OnKYCApproved(ctx context.Context, userID uuid.UUID)
}

// SalaryAccountResponse is the user's salary account, to share with their
// employer once active.
type SalaryAccountResponse struct {
	Status SalaryAccountStatus `json:"status" example:"active" enums:"not_started,pending,active,failed"`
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
