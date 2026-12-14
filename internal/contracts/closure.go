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

// AccountClosure says whose account closed, who closed it and when.
type AccountClosure struct {
	UserID    uuid.UUID
	ActorType ActorType
	// ActorID is the user, or the admin who closed it.
	ActorID uuid.UUID
	At      time.Time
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

var (
	ErrAccountNotEmpty = NewError(ErrBusinessRule, "account_not_empty",
		"your account still holds money or payments in progress, so it can't be closed yet")
	ErrAccountClosed = NewError(ErrForbidden, "account_closed", "this account is closed")
)
