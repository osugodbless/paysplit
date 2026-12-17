package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Beneficiary categories.
var BeneficiaryCategories = []string{"family", "personal", "rent", "utilities", "education", "bills", "other"}

// Beneficiaries lets other modules find a user's beneficiaries, for example
// to check a split rule's destination or to send a transfer.
type Beneficiaries interface {
	// Get returns the user's live beneficiary, or ErrBeneficiaryNotFound.
	Get(ctx context.Context, userID, beneficiaryID uuid.UUID) (Beneficiary, error)
	// Snapshot returns a beneficiary even after it was deleted, for
	// history such as past transfers.
	Snapshot(ctx context.Context, userID, beneficiaryID uuid.UUID) (Beneficiary, error)
}

// BeneficiaryGuard is asked before a beneficiary is deleted; a module that
// depends on it returns ErrBeneficiaryInUse to block that.
type BeneficiaryGuard interface {
	CheckBeneficiaryDelete(ctx context.Context, userID, beneficiaryID uuid.UUID) error
}

type Beneficiary struct {
	ID            uuid.UUID
	UserID        uuid.UUID
	Name          string
	Category      string
	BankCode      string
	BankName      string
	AccountNumber string
	AccountName   string
	RecipientCode string
	Narration     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	DeletedAt     *time.Time
}

type ResolveAccountRequest struct {
	BankCode      string `json:"bank_code" example:"058"`
	AccountNumber string `json:"account_number" example:"0123456789" minLength:"10" maxLength:"10"`
}

type ResolveAccountResponse struct {
	BankCode string `json:"bank_code" example:"058"`
	BankName string `json:"bank_name" example:"Guaranty Trust Bank"`
	// Only the last four digits are shown.
	AccountNumber string `json:"account_number" example:"******6789"`
	AccountName   string `json:"account_name" example:"ADA LOVELACE"`
}

type CreateBeneficiaryRequest struct {
	Name          string `json:"name" example:"Mum" maxLength:"60"`
	Category      string `json:"category" example:"family" enums:"family,personal,rent,utilities,education,bills,other"`
	BankCode      string `json:"bank_code" example:"058"`
	AccountNumber string `json:"account_number" example:"0123456789" minLength:"10" maxLength:"10"`
	// Optional transfer narration.
	Narration string `json:"narration,omitempty" example:"Monthly upkeep" maxLength:"100"`
}

// UpdateBeneficiaryRequest changes only the fields sent. A new bank or
// account number is looked up again before it is saved.
type UpdateBeneficiaryRequest struct {
	Name          *string `json:"name,omitempty" example:"Mum"`
	Category      *string `json:"category,omitempty" example:"family"`
	BankCode      *string `json:"bank_code,omitempty" example:"044"`
	AccountNumber *string `json:"account_number,omitempty" example:"0123456789"`
	// An empty string removes the narration.
	Narration *string `json:"narration,omitempty" example:"Monthly upkeep"`
}

type BeneficiaryResponse struct {
	ID       uuid.UUID `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea1"`
	Name     string    `json:"name" example:"Mum"`
	Category string    `json:"category" example:"family"`
	BankCode string    `json:"bank_code" example:"058"`
	BankName string    `json:"bank_name" example:"Guaranty Trust Bank"`
	// Only the last four digits are shown.
	AccountNumber string    `json:"account_number" example:"******6789"`
	AccountName   string    `json:"account_name" example:"ADA LOVELACE"`
	Narration     string    `json:"narration" example:"Monthly upkeep"`
	CreatedAt     time.Time `json:"created_at" example:"2026-12-12T09:00:00Z"`
	UpdatedAt     time.Time `json:"updated_at" example:"2026-12-12T09:00:00Z"`
}

// BeneficiaryRuleSource finds the split rule that pays a beneficiary, or nil.
type BeneficiaryRuleSource interface {
	RuleForBeneficiary(ctx context.Context, userID, beneficiaryID uuid.UUID) (*RuleRef, error)
}

// BeneficiaryTransferSource lists the newest transfers to a beneficiary.
type BeneficiaryTransferSource interface {
	RecentTransfers(ctx context.Context, userID, beneficiaryID uuid.UUID, limit int) ([]BeneficiaryTransfer, error)
}

type BeneficiaryTransfer struct {
	ID uuid.UUID `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5eb1"`
	// Kobo: 5000000 is ₦50,000.00.
	Amount    int64     `json:"amount" example:"5000000"`
	Status    string    `json:"status" example:"success"`
	Reference string    `json:"reference" example:"tr_0193f0a27c1e7b559d2a3f1c2b4d5eb1"`
	CreatedAt time.Time `json:"created_at" example:"2026-12-12T09:00:00Z"`
}

// BeneficiaryDetailResponse has no balance: money sent to a beneficiary
// leaves PaySplit.
type BeneficiaryDetailResponse struct {
	BeneficiaryResponse
	// Null when no split rule pays the beneficiary.
	SplitRule *RuleRef `json:"split_rule"`
	// The newest transfers to this beneficiary, newest first.
	RecentTransfers []BeneficiaryTransfer `json:"recent_transfers"`
}

type BeneficiaryListResponse struct {
	Beneficiaries []BeneficiaryResponse `json:"beneficiaries"`
}

type BeneficiaryCategoriesResponse struct {
	Categories []string `json:"categories" example:"family,personal,rent,utilities,education,bills,other"`
}

type BankListResponse struct {
	Banks []Bank `json:"banks"`
}

var (
	ErrBeneficiaryNotFound = NewError(ErrNotFound, "beneficiary_not_found", "beneficiary not found")
	ErrBeneficiaryExists   = NewError(ErrConflict, "beneficiary_exists",
		"you already saved a beneficiary with this bank account")
	ErrBeneficiaryInUse = NewError(ErrBusinessRule, "beneficiary_in_use",
		"this beneficiary has an active split rule or a pending transfer")
	ErrBeneficiaryLimitReached = NewError(ErrBusinessRule, "beneficiary_limit_reached",
		"you have reached the limit of 100 beneficiaries")
)

// BeneficiaryLister gives admin views a user's beneficiaries with the
// account numbers already masked.
type BeneficiaryLister interface {
	// ListBeneficiaries returns the user's beneficiaries, oldest first.
	ListBeneficiaries(ctx context.Context, userID uuid.UUID) ([]BeneficiaryResponse, error)
}
