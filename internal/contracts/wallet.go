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

// WalletLister lists a user's live wallets with their ledger balances,
// oldest first.
type WalletLister interface {
	ListWallets(ctx context.Context, userID uuid.UUID) ([]Wallet, error)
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

// WalletPendingSource reports money on its way out of a wallet that the
// balance does not show as gone yet.
type WalletPendingSource interface {
	PendingForWallet(ctx context.Context, userID, walletID uuid.UUID) (int64, error)
}

// WalletRuleSource finds the split rule that funds a wallet, or nil.
type WalletRuleSource interface {
	RuleForWallet(ctx context.Context, userID, walletID uuid.UUID) (*RuleRef, error)
}

// RuleRef is the split rule linked to a wallet or beneficiary: enough to
// show what it does, with its id to open or reconfigure it under
// /v1/rules/{id}.
type RuleRef struct {
	ID     uuid.UUID  `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e80"`
	Name   string     `json:"name" example:"Monthly salary split"`
	Status RuleStatus `json:"status" example:"active" enums:"draft,active,paused"`
	Method RuleMethod `json:"method" example:"percentage" enums:"fixed,percentage"`
	// Kobo; null for percentage rules.
	Amount *int64 `json:"amount" example:"5000000" extensions:"x-nullable"`
	// Basis points (2500 is 25%); null for fixed rules.
	BasisPoints *int `json:"basis_points" example:"2500" extensions:"x-nullable"`
	Priority    int  `json:"priority" example:"1"`
}

type WalletDetailResponse struct {
	WalletResponse
	// Null when the wallet has no target.
	TargetProgress *TargetProgress `json:"target_progress"`
	// Kobo moved into the wallet, net of reversals.
	TotalAllocated int64 `json:"total_allocated" example:"15000000"`
	// Kobo moved back to the salary account, net of reversals.
	TotalReturned int64 `json:"total_returned" example:"2500000"`
	// Kobo on its way out and not yet settled.
	PendingAmount int64 `json:"pending_amount" example:"0"`
	// Null when no split rule funds the wallet.
	SplitRule *RuleRef `json:"split_rule"`
	// The newest entries; the full history is GET /v1/wallets/{id}/activity.
	RecentActivity []WalletActivity `json:"recent_activity"`
}

type TargetProgress struct {
	// Balance over target in basis points, rounded down and capped at 10000.
	ProgressBps int64 `json:"progress_bps" example:"2500"`
	// Kobo still needed; 0 once reached.
	Remaining int64 `json:"remaining" example:"37500000"`
	Reached   bool  `json:"reached" example:"false"`
}

type WalletActivity struct {
	ID uuid.UUID `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e90"`
	// Signed kobo: positive came into the wallet.
	Amount int64 `json:"amount" example:"12500000"`
	// Kobo in the wallet after this entry.
	BalanceAfter int64     `json:"balance_after" example:"12500000"`
	Kind         string    `json:"kind" example:"split_allocation"`
	Description  string    `json:"description" example:"December salary split"`
	CreatedAt    time.Time `json:"created_at" example:"2026-12-12T09:00:00Z"`
}

type WalletActivityResponse struct {
	Activity []WalletActivity `json:"activity"`
	// Pass as before to get the next page; null on the last page.
	NextBefore *uuid.UUID `json:"next_before" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e90"`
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
