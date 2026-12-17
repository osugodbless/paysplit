package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type AllocationOutcome string

const (
	AllocationAllocated AllocationOutcome = "allocated"
	// The rule asked for more than was left after the rules before it.
	AllocationSkippedInsufficientFunds AllocationOutcome = "skipped_insufficient_funds"
	// The rule's percentage of the salary rounds down to zero kobo.
	AllocationSkippedZeroAmount AllocationOutcome = "skipped_zero_amount"
)

// AllocationRule is one rule as the split engine sees it. Exactly one of
// Amount (fixed, kobo) and BasisPoints (percentage) is set by Method.
type AllocationRule struct {
	RuleID      uuid.UUID
	Method      RuleMethod
	Amount      int64
	BasisPoints int64
}

type Allocation struct {
	RuleID uuid.UUID
	// What the rule asks for: its fixed amount, or its share of the base
	// rounded down to the kobo.
	Requested int64
	// What was left for this rule after the rules before it.
	Available int64
	// Requested when allocated, otherwise 0. A rule is never part paid.
	Amount  int64
	Outcome AllocationOutcome
}

type AllocationPlan struct {
	// In the order the rules were given.
	Allocations []Allocation
	Allocated   int64
	// Available minus Allocated; it stays in the salary account.
	Remaining int64
}

// Allocator plans how available kobo is shared out by rules already in
// execution order. Percentages are of base, the original salary, however
// much earlier rules took. It never allocates more than available.
type Allocator func(base, available int64, rules []AllocationRule) (AllocationPlan, error)

// MaxRunNowIncomes bounds the unsplit incomes one Run Now previews or
// splits.
const MaxRunNowIncomes = 12

// RunNowRequest picks what Run Now splits: one unsplit income, or all of
// them. Set exactly one of the two.
type RunNowRequest struct {
	// An unsplit income from GET /v1/splits/run-now.
	IncomeID *uuid.UUID `json:"income_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea0" extensions:"x-nullable"`
	// Split every unsplit income, oldest first, up to 12.
	All bool `json:"all" example:"false"`
}

// UnsplitIncomePreview is what splitting one income on its own would do
// now.
type UnsplitIncomePreview struct {
	Income SalaryIncome `json:"income"`
	// Kobo the split may spend: the income, or the salary balance if that
	// is less.
	Available int64 `json:"available" example:"50000000"`
	// The active rules in execution order.
	Lines []RulePreviewLine `json:"lines"`
	// Kobo the rules would take.
	Allocated int64 `json:"allocated" example:"12500000"`
	// Kobo of the income that would stay in the salary account, never to be
	// split again.
	Remaining int64 `json:"remaining" example:"37500000"`
}

type RunNowPreviewResponse struct {
	// Oldest first, at most 12. Splitting all of them runs in this order,
	// each against what the ones before it left.
	Incomes []UnsplitIncomePreview `json:"incomes"`
	// More unsplit incomes wait beyond these.
	More bool `json:"more" example:"false"`
}

// SplitItemCounts counts a run's items by status.
type SplitItemCounts struct {
	Successful int `json:"successful" example:"1"`
	Pending    int `json:"pending" example:"1"`
	Failed     int `json:"failed" example:"0"`
	Skipped    int `json:"skipped" example:"1"`
}

// SplitItemResponse is one rule in a run, with the rule and its
// destination as they were.
type SplitItemResponse struct {
	ID              uuid.UUID           `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5f10"`
	Position        int                 `json:"position" example:"1"`
	RuleID          uuid.UUID           `json:"rule_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e80"`
	RuleName        string              `json:"rule_name" example:"Mum"`
	DestinationType RuleDestinationType `json:"destination_type" example:"beneficiary" enums:"wallet,beneficiary"`
	DestinationID   uuid.UUID           `json:"destination_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e90"`
	DestinationName string              `json:"destination_name" example:"Mum"`
	Method          RuleMethod          `json:"method" example:"fixed" enums:"fixed,percentage"`
	// The rule as it ran: kobo for fixed, basis points (2500 is 25%) for
	// percentage; the other is null.
	Amount      *int64 `json:"amount" example:"2000000" extensions:"x-nullable"`
	BasisPoints *int   `json:"basis_points" example:"2500" extensions:"x-nullable"`
	// 1 ran first.
	Priority int `json:"priority" example:"1"`
	// Kobo asked for and left for this rule; actual is what it got.
	Requested int64 `json:"requested" example:"2000000"`
	Available int64 `json:"available" example:"10000000"`
	Actual    int64 `json:"actual" example:"2000000"`
	// pending while a beneficiary transfer settles.
	Status string `json:"status" example:"pending" enums:"successful,pending,failed,skipped"`
	// Why a rule was skipped; null otherwise.
	SkipReason *string `json:"skip_reason" example:"insufficient_funds" enums:"insufficient_funds,zero_amount" extensions:"x-nullable"`
	// Why a transfer failed; its money went back to the salary account.
	FailureReason *PayoutFailure `json:"failure_reason" example:"rejected" extensions:"x-nullable"`
	// The beneficiary payout's latest attempt; null for wallets and for
	// rules that paid nothing.
	Transfer *PayoutStatus `json:"transfer" extensions:"x-nullable"`
}

// SplitRunResponse is one income shared out by rules. Kobo amounts add up:
// to_wallets + to_beneficiaries + remainder = base.
type SplitRunResponse struct {
	ID       uuid.UUID `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5f00"`
	IncomeID uuid.UUID `json:"income_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea0"`
	// manual for Run Now, automatic when the salary arrived.
	Trigger string `json:"trigger" example:"manual" enums:"automatic,manual"`
	Status  string `json:"status" example:"pending" enums:"pending,successful,partially_completed,failed"`
	// Kobo.
	Base            int64               `json:"base" example:"10000000"`
	Available       int64               `json:"available" example:"10000000"`
	ToWallets       int64               `json:"to_wallets" example:"3000000"`
	ToBeneficiaries int64               `json:"to_beneficiaries" example:"2000000"`
	Remainder       int64               `json:"remainder" example:"5000000"`
	Counts          SplitItemCounts     `json:"counts"`
	Items           []SplitItemResponse `json:"items"`
	CreatedAt       time.Time           `json:"created_at" example:"2026-12-13T09:00:00Z"`
	UpdatedAt       time.Time           `json:"updated_at" example:"2026-12-13T09:00:00Z"`
}

type RunNowResponse struct {
	// One run per income split, oldest income first.
	Runs []SplitRunResponse `json:"runs"`
	// Unsplit incomes are left for another Run Now.
	More bool `json:"more" example:"false"`
}

var ErrNothingToSplit = NewError(ErrBusinessRule, "nothing_to_split", "no salary payment is waiting to be split")

// SplitRunSummary is one run in the history, without its items.
type SplitRunSummary struct {
	ID       uuid.UUID `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5f00"`
	IncomeID uuid.UUID `json:"income_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea0"`
	Trigger  string    `json:"trigger" example:"automatic" enums:"automatic,manual"`
	Status   string    `json:"status" example:"successful" enums:"pending,successful,partially_completed,failed"`
	// Kobo: the salary received, what the split could spend, and where it
	// went. to_wallets + to_beneficiaries + remainder = base.
	Base            int64           `json:"base" example:"10000000"`
	Available       int64           `json:"available" example:"10000000"`
	ToWallets       int64           `json:"to_wallets" example:"3000000"`
	ToBeneficiaries int64           `json:"to_beneficiaries" example:"2000000"`
	Remainder       int64           `json:"remainder" example:"5000000"`
	Counts          SplitItemCounts `json:"counts"`
	CreatedAt       time.Time       `json:"created_at" example:"2026-12-13T09:00:00Z"`
	UpdatedAt       time.Time       `json:"updated_at" example:"2026-12-13T09:05:00Z"`
}

type SplitRunListResponse struct {
	// Newest first.
	Runs []SplitRunSummary `json:"runs"`
	// Pass as before to get the next page; null on the last page.
	NextBefore *uuid.UUID `json:"next_before" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5f00" extensions:"x-nullable"`
}

// PayoutStatus is the latest attempt to pay a split item to a beneficiary.
type PayoutStatus struct {
	TransferID uuid.UUID `json:"transfer_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea1"`
	// queued, sending, submitted and unknown are still in flight.
	Status string `json:"status" example:"submitted" enums:"queued,sending,submitted,unknown,successful,failed,reversed"`
	// 1 for the first attempt; a payout that never reached the provider is
	// sent again under a new reference.
	Attempt   int       `json:"attempt" example:"1"`
	Reference string    `json:"reference" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea1"`
	UpdatedAt time.Time `json:"updated_at" example:"2026-12-13T09:00:05Z"`
}

// PayoutStatuses reports the latest payout attempt of split items.
type PayoutStatuses interface {
	// LatestPayouts maps each item that has a payout to its newest attempt.
	LatestPayouts(ctx context.Context, itemIDs []uuid.UUID) (map[uuid.UUID]PayoutStatus, error)
}

var ErrSplitRunNotFound = NewError(ErrNotFound, "split_run_not_found", "split not found")

// SplitRunReader gives admin views the runs of salary receipts.
type SplitRunReader interface {
	// RunsForIncomes maps each income that was split to its run.
	RunsForIncomes(ctx context.Context, incomeIDs []uuid.UUID) (map[uuid.UUID]SplitRunSummary, error)
	// RunForIncome returns the income's run with its items, or nil.
	RunForIncome(ctx context.Context, incomeID uuid.UUID) (*SplitRunResponse, error)
	// History returns a page of the user's runs, newest first.
	History(ctx context.Context, userID uuid.UUID, before *uuid.UUID, limit int) (SplitRunListResponse, error)
}
