package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Wallet categories.
var WalletCategories = []string{"savings", "emergency", "rent", "bills", "education", "travel", "investment", "other"}

// Wallets lets other modules find a user's wallets, for example to check a
// split rule's destination.
type Wallets interface {
	// Get returns the user's live wallet, or ErrWalletNotFound for a wallet
	// that is deleted or belongs to someone else.
	Get(ctx context.Context, userID, walletID uuid.UUID) (Wallet, error)
}

// WalletGuard is asked before a wallet is deleted. Modules with pending
// work on a wallet (an active rule, a transfer in flight) provide one and
// return ErrWalletInUse to block it.
type WalletGuard interface {
	CheckWalletDelete(ctx context.Context, userID, walletID uuid.UUID) error
}

type Wallet struct {
	ID              uuid.UUID
	UserID          uuid.UUID
	Name            string
	Category        string
	TargetAmount    *int64
	Description     string
	LedgerAccountID uuid.UUID
	// Balance is read from the ledger.
	Balance   int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

type CreateWalletRequest struct {
	Name     string `json:"name" example:"Rent" maxLength:"60"`
	Category string `json:"category" example:"rent" enums:"savings,emergency,rent,bills,education,travel,investment,other"`
	// Kobo, optional: 50000000 is ₦500,000.00.
	TargetAmount *int64 `json:"target_amount,omitempty" example:"50000000" minimum:"1"`
	Description  string `json:"description,omitempty" example:"Saving for January rent" maxLength:"280"`
}

type UpdateWalletRequest struct {
	Name     *string `json:"name,omitempty" example:"House rent" maxLength:"60"`
	Category *string `json:"category,omitempty" example:"rent" enums:"savings,emergency,rent,bills,education,travel,investment,other"`
	// Kobo; null removes the target.
	TargetAmount Nullable[int64] `json:"target_amount" swaggertype:"integer" example:"60000000" extensions:"x-nullable"`
	// An empty string removes the description.
	Description *string `json:"description,omitempty" example:"Rent for the new flat" maxLength:"280"`
}

type WalletResponse struct {
	ID       uuid.UUID `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e71"`
	Name     string    `json:"name" example:"Rent"`
	Category string    `json:"category" example:"rent"`
	// Kobo, or null with no target.
	TargetAmount *int64 `json:"target_amount" example:"50000000"`
	Description  string `json:"description" example:"Saving for January rent"`
	// Kobo, from the ledger: 12500000 is ₦125,000.00.
	Balance   int64     `json:"balance" example:"12500000"`
	CreatedAt time.Time `json:"created_at" example:"2026-12-12T09:00:00Z"`
	UpdatedAt time.Time `json:"updated_at" example:"2026-12-12T09:00:00Z"`
}

type WalletListResponse struct {
	Wallets []WalletResponse `json:"wallets"`
}

type WalletCategoriesResponse struct {
	Categories []string `json:"categories" example:"savings,emergency,rent,bills,education,travel,investment,other"`
}

var (
	ErrWalletNotFound  = NewError(ErrNotFound, "wallet_not_found", "wallet not found")
	ErrWalletNameTaken = NewError(ErrConflict, "wallet_name_taken", "you already have a wallet with this name")
	ErrWalletNotEmpty  = NewError(ErrBusinessRule, "wallet_not_empty",
		"move the balance out of this wallet before deleting it")
	ErrWalletInUse = NewError(ErrBusinessRule, "wallet_in_use",
		"this wallet has an active split rule or a pending transfer")
	ErrWalletLimitReached = NewError(ErrBusinessRule, "wallet_limit_reached",
		"you have reached the limit of 20 wallets")
)
