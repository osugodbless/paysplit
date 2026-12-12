// Package engine is the split arithmetic: no I/O, no clock, no state.
package engine

import (
	"fmt"
	"math"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const fullBasisPoints = 10_000

var _ contracts.Allocator = Allocate

// Allocate walks the rules in the order given. A rule gets its whole
// requested amount when that much is left, and nothing otherwise; later
// rules still get their turn. Percentages round down, so the plan never
// exceeds available.
func Allocate(base, available int64, rules []contracts.AllocationRule) (contracts.AllocationPlan, error) {
	if base < 0 || available < 0 {
		return contracts.AllocationPlan{}, fmt.Errorf("allocate: negative amount: %w", contracts.ErrInvalidInput)
	}
	if base > math.MaxInt64/fullBasisPoints {
		return contracts.AllocationPlan{}, fmt.Errorf("allocate: base too large: %w", contracts.ErrInvalidInput)
	}
	var totalBP int64
	for _, r := range rules {
		switch r.Method {
		case contracts.RuleFixed:
			if r.Amount < 1 || r.BasisPoints != 0 {
				return contracts.AllocationPlan{}, fmt.Errorf("allocate: rule %s: bad fixed amount: %w", r.RuleID, contracts.ErrInvalidInput)
			}
		case contracts.RulePercentage:
			if r.BasisPoints < 1 || r.BasisPoints > fullBasisPoints || r.Amount != 0 {
				return contracts.AllocationPlan{}, fmt.Errorf("allocate: rule %s: bad basis points: %w", r.RuleID, contracts.ErrInvalidInput)
			}
			totalBP += r.BasisPoints
		default:
			return contracts.AllocationPlan{}, fmt.Errorf("allocate: rule %s: method %q: %w", r.RuleID, r.Method, contracts.ErrInvalidInput)
		}
	}
	if totalBP > fullBasisPoints {
		return contracts.AllocationPlan{}, fmt.Errorf("allocate: %w", contracts.ErrRulePercentOver)
	}

	plan := contracts.AllocationPlan{Allocations: make([]contracts.Allocation, 0, len(rules)), Remaining: available}
	for _, r := range rules {
		a := contracts.Allocation{RuleID: r.RuleID, Requested: r.Amount, Available: plan.Remaining}
		if r.Method == contracts.RulePercentage {
			a.Requested = base * r.BasisPoints / fullBasisPoints
		}
		switch {
		case a.Requested == 0:
			a.Outcome = contracts.AllocationSkippedZeroAmount
		case a.Requested > plan.Remaining:
			a.Outcome = contracts.AllocationSkippedInsufficientFunds
		default:
			a.Outcome = contracts.AllocationAllocated
			a.Amount = a.Requested
			plan.Remaining -= a.Amount
			plan.Allocated += a.Amount
		}
		plan.Allocations = append(plan.Allocations, a)
	}
	return plan, nil
}
