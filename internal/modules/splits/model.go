package splits

import (
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// Trigger says what started a run.
type Trigger string

const (
	TriggerAutomatic Trigger = "automatic"
	TriggerManual    Trigger = "manual"
)

type RunStatus string

const (
	// Some beneficiary transfers are still waiting to settle.
	RunPending RunStatus = "pending"
	// Every rule was paid.
	RunSuccessful RunStatus = "successful"
	// At least one rule was paid and another was skipped or failed.
	RunPartiallyCompleted RunStatus = "partially_completed"
	// No rule was paid.
	RunFailed RunStatus = "failed"
)

type ItemStatus string

const (
	ItemSuccessful ItemStatus = "successful"
	// A beneficiary's money is held until its transfer settles.
	ItemPending ItemStatus = "pending"
	ItemFailed  ItemStatus = "failed"
	ItemSkipped ItemStatus = "skipped"
)

type SkipReason string

const (
	SkipInsufficientFunds SkipReason = "insufficient_funds"
	SkipZeroAmount        SkipReason = "zero_amount"
)

// Run is one income shared out by the user's active rules. Kobo amounts
// always add up: ToWallets + ToBeneficiaries + Remainder = Base.
type Run struct {
	ID              uuid.UUID
	UserID          uuid.UUID
	IncomeID        uuid.UUID
	Trigger         Trigger
	Base            int64
	Available       int64
	ToWallets       int64
	ToBeneficiaries int64
	Remainder       int64
	// Nil when nothing moved.
	JournalID *uuid.UUID
	Status    RunStatus
	CreatedAt time.Time
	UpdatedAt time.Time
	Items     []Item
}

// Item is one rule in a run, with the rule and destination as they were.
type Item struct {
	ID              uuid.UUID
	RunID           uuid.UUID
	Position        int
	RuleID          uuid.UUID
	RuleName        string
	DestinationType contracts.RuleDestinationType
	DestinationID   uuid.UUID
	DestinationName string
	Method          contracts.RuleMethod
	Amount          *int64
	BasisPoints     *int
	Priority        int
	Requested       int64
	Available       int64
	Actual          int64
	Status          ItemStatus
	SkipReason      *SkipReason
	// Why a beneficiary payout failed; its money went back to salary.
	FailureReason *contracts.PayoutFailure
	CreatedAt     time.Time
	UpdatedAt     time.Time
	// payout is the transfer a pending item asks for, while its run is made.
	payout *contracts.PayoutRequest
	// category and walletAccount are the wallet's, for the transaction
	// history.
	category      string
	walletAccount uuid.UUID
}

// rollUp is a run's status from its items: pending while any transfer is
// waiting, failed when nothing was paid, successful when everything was.
func rollUp(items []Item) RunStatus {
	var paid, pending, missed int
	for _, it := range items {
		switch it.Status {
		case ItemSuccessful:
			paid++
		case ItemPending:
			pending++
		default:
			missed++
		}
	}
	switch {
	case pending > 0:
		return RunPending
	case paid == 0:
		return RunFailed
	case missed == 0:
		return RunSuccessful
	default:
		return RunPartiallyCompleted
	}
}
