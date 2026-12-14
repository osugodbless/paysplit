package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// ClosureCheck reports what keeps a user's account from closing: money a
// module holds for the user, or work it hasn't finished. None means the
// module has nothing left for the user.
type ClosureCheck interface {
	ClosureBlockers(ctx context.Context, userID uuid.UUID) ([]ClosureBlocker, error)
}

// ClosureListener acts on an account closing, in the closing unit of work;
// an error stops the closure. It keeps every record it holds.
type ClosureListener interface {
	OnAccountClosed(ctx context.Context, c AccountClosure) error
}

// ReopenListener acts on a closed account reopening, in the reopening unit
// of work; an error stops it.
type ReopenListener interface {
	OnAccountReopened(ctx context.Context, c AccountClosure) error
}

// AccountClosure says whose account closed or reopened, who did it, when
// and why.
type AccountClosure struct {
	UserID    uuid.UUID
	ActorType ActorType
	// ActorID is the user, or the admin who acted.
	ActorID uuid.UUID
	At      time.Time
	// Reason is the admin's note; empty when users close their own.
	Reason string
}

// Closure blocker codes.
const (
	BlockerMoneyLeft        = "money_left"
	BlockerTransfersPending = "transfers_pending"
	BlockerSalaryUnsplit    = "salary_unsplit"
)

// ClosureBlocker is one thing to settle before the account can close.
type ClosureBlocker struct {
	Code    string `json:"code" example:"money_left" enums:"money_left,transfers_pending,salary_unsplit"`
	Message string `json:"message" example:"₦12,500.00 is still held for you. Contact support to close an account that holds money."`
}

type ClosureStatusResponse struct {
	// CanClose is true when there are no blockers.
	CanClose bool `json:"can_close" example:"false"`
	// Blockers, in a fixed order; empty when the account can close.
	Blockers []ClosureBlocker `json:"blockers"`
}

type CloseAccountRequest struct {
	CurrentPassword string `json:"current_password" example:"correct-horse-battery"`
}

type CloseAccountInput struct {
	CurrentPassword string
}

// AdminAccountActionRequest closes or reopens a user's account.
type AdminAccountActionRequest struct {
	// Why, for the audit log: 1 to 500 characters.
	Reason string `json:"reason" example:"Customer asked by phone to close; wallets hold ₦12,500.00, frozen until reopened."`
	// The admin's own password.
	CurrentPassword string `json:"current_password" example:"staple-orbit-lantern"`
}

type AdminAccountActionInput struct {
	Reason          string
	CurrentPassword string
}

// AdminClosureResponse is a user's account as support sees it before
// closing or reopening it.
type AdminClosureResponse struct {
	UserID uuid.UUID `json:"user_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e60"`
	Closed bool      `json:"closed" example:"false"`
	// Null while the account is open.
	ClosedAt *time.Time `json:"closed_at" example:"2026-12-14T09:00:00Z" extensions:"x-nullable"`
	// What the user would have to settle to close it themselves. An admin
	// can close it anyway; what is held stays frozen until it reopens.
	Blockers []ClosureBlocker `json:"blockers"`
}

var (
	ErrAccountAlreadyClosed = NewError(ErrConflict, "account_already_closed", "this account is already closed")
	ErrAccountNotClosed     = NewError(ErrConflict, "account_not_closed", "this account isn't closed")
	ErrAccountNotEmpty      = NewError(ErrBusinessRule, "account_not_empty",
		"your account still holds money or payments in progress, so it can't be closed yet")
	ErrAccountClosed = NewError(ErrForbidden, "account_closed", "this account is closed")
)
