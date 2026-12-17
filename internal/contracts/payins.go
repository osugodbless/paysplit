package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// PayinStatus is where an admin test pay-in stands. It is confirmed only
// once the salary account has recorded the income, after the provider's
// event and a verify call.
type PayinStatus string

const (
	PayinProcessing PayinStatus = "processing"
	PayinConfirmed  PayinStatus = "confirmed"
	PayinFailed     PayinStatus = "failed"
)

type CreatePayinRequest struct {
	UserID uuid.UUID `json:"user_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e60"`
	// Kobo, from 10000 (₦100.00) to 1000000000 (₦10,000,000.00).
	Amount int64 `json:"amount" example:"50000000" minimum:"10000" maximum:"1000000000"`
}

type PayinUser struct {
	ID        uuid.UUID `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e60"`
	FirstName string    `json:"first_name" example:"Ada"`
	LastName  string    `json:"last_name" example:"Lovelace"`
	Email     string    `json:"email" example:"ada@example.com"`
}

// PayinBlock says why a user can't receive a test pay-in.
type PayinBlock struct {
	Code    string `json:"code" example:"payin_kyc_required"`
	Message string `json:"message" example:"this user hasn't passed identity verification"`
}

// PayinEligibilityResponse is what an admin reviews before a pay-in.
type PayinEligibilityResponse struct {
	User     PayinUser `json:"user"`
	Eligible bool      `json:"eligible" example:"true"`
	// Null when eligible.
	Block         *PayinBlock           `json:"block" extensions:"x-nullable"`
	KYCStatus     KYCStatus             `json:"kyc_status" example:"approved"`
	SalaryAccount SalaryAccountResponse `json:"salary_account"`
	// The rules a confirmed pay-in would run, in execution order.
	ActiveRules []RuleResponse `json:"active_rules"`
}

// PayinEligibilities checks many customers at once by the rule a pay-in
// uses.
type PayinEligibilities interface {
	// PayinChecks returns a check for every id.
	PayinChecks(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]PayinCheck, error)
}

// PayinCheck says whether a customer can receive a test pay-in, and why
// not.
type PayinCheck struct {
	KYCStatus           KYCStatus           `json:"kyc_status" example:"approved"`
	SalaryAccountStatus SalaryAccountStatus `json:"salary_account_status" example:"active" enums:"not_started,pending,active,failed,closed"`
	Eligible            bool                `json:"eligible" example:"true"`
	// Null when eligible.
	Block *PayinBlock `json:"block" extensions:"x-nullable"`
}

type PayinResponse struct {
	ID     uuid.UUID `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5eb0"`
	UserID uuid.UUID `json:"user_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e60"`
	// Kobo: 50000000 is ₦500,000.00.
	Amount int64 `json:"amount" example:"50000000"`
	// The provider reference; the income and its journal carry it too.
	Reference string      `json:"reference" example:"payin-0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5eb0"`
	Status    PayinStatus `json:"status" example:"confirmed" enums:"processing,confirmed,failed"`
	// The provider's last answer to the charge, such as success.
	ProviderStatus string `json:"provider_status" example:"success"`
	// Why it failed; empty otherwise.
	Reason      string    `json:"reason" example:""`
	InitiatedBy uuid.UUID `json:"initiated_by" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e50"`
	CreatedAt   time.Time `json:"created_at" example:"2026-12-12T09:00:00Z"`
	UpdatedAt   time.Time `json:"updated_at" example:"2026-12-12T09:00:04Z"`
	// The recorded income; null until confirmed.
	Income *SalaryIncome `json:"income" extensions:"x-nullable"`
	// The split the income started: its status (pending while a transfer
	// is unconfirmed), where the money went and the remainder left in the
	// salary account. Null until the income is split.
	Split *SplitRunSummary `json:"split" extensions:"x-nullable"`
}

// PayinDetailResponse is a pay-in with every rule its split ran.
type PayinDetailResponse struct {
	PayinResponse
	// In the order they ran, as they were then: what each asked for, what
	// was left for it and what it got, with its status and the reason it was
	// skipped or failed. Empty until split.
	SplitItems []SplitItemResponse `json:"split_items"`
}

type PayinListResponse struct {
	// Newest first, at most 50.
	Payins []PayinResponse `json:"payins"`
}

var (
	ErrPayinNotFound    = NewError(ErrNotFound, "payin_not_found", "pay-in not found")
	ErrPayinKYCRequired = NewError(ErrBusinessRule, "payin_kyc_required",
		"this user hasn't passed identity verification")
	ErrPayinNoSalaryAccount = NewError(ErrBusinessRule, "payin_no_salary_account",
		"this user has no active salary account")
)
