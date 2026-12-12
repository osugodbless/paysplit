package contracts

import "github.com/google/uuid"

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
