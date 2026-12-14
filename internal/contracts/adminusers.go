package contracts

import (
	"time"

	"github.com/google/uuid"
)

// AdminStatsResponse is the platform at a glance.
type AdminStatsResponse struct {
	// Every customer who signed up, closed accounts included.
	RegisteredUsers int `json:"registered_users" example:"120"`
	// Customers who passed identity verification.
	VerifiedUsers   int `json:"verified_users" example:"85"`
	UnverifiedUsers int `json:"unverified_users" example:"35"`
	ClosedUsers     int `json:"closed_users" example:"2"`
	// Kobo, from confirmed salary receipts: 4250000000 is ₦42,500,000.00.
	SalaryPaid     int64 `json:"salary_paid" example:"4250000000"`
	SalaryPayments int   `json:"salary_payments" example:"96"`
}

// AdminUserSummary is one customer in the admin user list.
type AdminUserSummary struct {
	ID        uuid.UUID `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e60"`
	FirstName string    `json:"first_name" example:"Ada"`
	LastName  string    `json:"last_name" example:"Lovelace"`
	Email     string    `json:"email" example:"ada@example.com"`
	// Verified is true once identity verification is approved.
	Verified  bool       `json:"verified" example:"true"`
	Payin     PayinCheck `json:"payin"`
	Closed    bool       `json:"closed" example:"false"`
	CreatedAt time.Time  `json:"created_at" example:"2026-12-01T09:00:00Z"`
}

// AdminUserListResponse is one page of customers, newest first.
type AdminUserListResponse struct {
	Users []AdminUserSummary `json:"users"`
	// NextBefore fetches the next, older page; null on the last page.
	NextBefore *uuid.UUID `json:"next_before" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e60" extensions:"x-nullable"`
}

// AdminUserDetail is one customer with their verification and salary
// account.
type AdminUserDetail struct {
	ID        uuid.UUID `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e60"`
	FirstName string    `json:"first_name" example:"Ada"`
	LastName  string    `json:"last_name" example:"Lovelace"`
	Email     string    `json:"email" example:"ada@example.com"`
	// Masked; null until set.
	Phone   *string `json:"phone" example:"+234******4567" extensions:"x-nullable"`
	Country *string `json:"country" example:"NG" extensions:"x-nullable"`
	// Day of the month salary is expected; null until set.
	SalaryDay     *int                  `json:"salary_day" example:"25" extensions:"x-nullable"`
	EmailVerified bool                  `json:"email_verified" example:"true"`
	CreatedAt     time.Time             `json:"created_at" example:"2026-12-01T09:00:00Z"`
	ClosedAt      *time.Time            `json:"closed_at" example:"2026-12-14T09:00:00Z" extensions:"x-nullable"`
	Verification  EligibilityStatus     `json:"verification"`
	SalaryAccount SalaryAccountResponse `json:"salary_account"`
	Payin         PayinCheck            `json:"payin"`
}
