package contracts

import (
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
