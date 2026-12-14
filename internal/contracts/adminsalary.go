package contracts

import (
	"time"

	"github.com/google/uuid"
)

// AdminCustomerRef names the customer a record belongs to.
type AdminCustomerRef struct {
	ID        uuid.UUID `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e60"`
	FirstName string    `json:"first_name" example:"Ada"`
	LastName  string    `json:"last_name" example:"Lovelace"`
	Email     string    `json:"email" example:"ada@example.com"`
}

// AdminSalaryTransaction is one confirmed salary receipt.
type AdminSalaryTransaction struct {
	ID       uuid.UUID        `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea0"`
	Customer AdminCustomerRef `json:"customer"`
	// Kobo: 50000000 is ₦500,000.00.
	Amount     int64     `json:"amount" example:"50000000"`
	Reference  string    `json:"reference" example:"payin-0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5eb0"`
	PaidAt     time.Time `json:"paid_at" example:"2026-12-12T09:00:05Z"`
	RecordedAt time.Time `json:"recorded_at" example:"2026-12-12T09:00:06Z"`
	// unsplit until a split run takes it.
	SplitStatus string `json:"split_status" example:"split" enums:"unsplit,split"`
	// The run that split it; null while unsplit.
	Split *SplitRunSummary `json:"split" extensions:"x-nullable"`
}

// AdminSalaryTransactionList is one page of receipts, newest first.
type AdminSalaryTransactionList struct {
	Transactions []AdminSalaryTransaction `json:"transactions"`
	// NextBefore fetches the next, older page; null on the last page.
	NextBefore *uuid.UUID `json:"next_before" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea0" extensions:"x-nullable"`
}

// AdminSalaryTransactionDetail is one receipt with its provider details and
// every rule its split ran, as it ran.
type AdminSalaryTransactionDetail struct {
	ID       uuid.UUID        `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea0"`
	Customer AdminCustomerRef `json:"customer"`
	// Kobo: 50000000 is ₦500,000.00.
	Amount    int64  `json:"amount" example:"50000000"`
	Reference string `json:"reference" example:"payin-0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5eb0"`
	// ProviderTransactionID is Paystack's id for the payment.
	ProviderTransactionID int64     `json:"provider_transaction_id" example:"4099260516"`
	Channel               string    `json:"channel" example:"dedicated_nuban"`
	PaidAt                time.Time `json:"paid_at" example:"2026-12-12T09:00:05Z"`
	RecordedAt            time.Time `json:"recorded_at" example:"2026-12-12T09:00:06Z"`
	SplitStatus           string    `json:"split_status" example:"split" enums:"unsplit,split"`
	// Null while unsplit. Each item keeps the rule and destination as they
	// were when it ran, with skip and failure reasons.
	Split *SplitRunResponse `json:"split" extensions:"x-nullable"`
}
