package engine_test

import (
	"errors"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/modules/splits/engine"
)

func fixed(n byte, kobo int64) contracts.AllocationRule {
	return contracts.AllocationRule{RuleID: uuid.UUID{n}, Method: contracts.RuleFixed, Amount: kobo}
}

func pct(n byte, bp int64) contracts.AllocationRule {
	return contracts.AllocationRule{RuleID: uuid.UUID{n}, Method: contracts.RulePercentage, BasisPoints: bp}
}

type line struct {
	requested, available, amount int64
	outcome                      contracts.AllocationOutcome
}

const (
	ok   = contracts.AllocationAllocated
	poor = contracts.AllocationSkippedInsufficientFunds
	zero = contracts.AllocationSkippedZeroAmount
)

func TestAllocate(t *testing.T) {
	tests := []struct {
		name            string
		base, available int64
		rules           []contracts.AllocationRule
		want            []line
		allocated       int64
	}{
		{"no rules keep everything", 50000000, 50000000, nil, nil, 0},
		{"zero salary skips every rule", 0, 0, []contracts.AllocationRule{fixed(1, 100), pct(2, 2500)},
			[]line{{100, 0, 0, poor}, {0, 0, 0, zero}}, 0},
		{"fixed then percentage of the original salary", 50000000, 50000000,
			[]contracts.AllocationRule{fixed(1, 20000000), pct(2, 5000)},
			[]line{{20000000, 50000000, 20000000, ok}, {25000000, 30000000, 25000000, ok}}, 45000000},
		{"100% in percentages takes everything", 50000000, 50000000,
			[]contracts.AllocationRule{pct(1, 2500), pct(2, 7500)},
			[]line{{12500000, 50000000, 12500000, ok}, {37500000, 37500000, 37500000, ok}}, 50000000},
		{"thirds round down and the kobo left stays", 100, 100,
			[]contracts.AllocationRule{pct(1, 3333), pct(2, 3333), pct(3, 3334)},
			[]line{{33, 100, 33, ok}, {33, 67, 33, ok}, {33, 34, 33, ok}}, 99},
		{"uneven kobo rounds down", 99999, 99999, []contracts.AllocationRule{pct(1, 1)},
			[]line{{9, 99999, 9, ok}}, 9},
		{"share below one kobo is skipped", 99, 99, []contracts.AllocationRule{pct(1, 100), fixed(2, 50)},
			[]line{{0, 99, 0, zero}, {50, 99, 50, ok}}, 50},
		{"a fixed rule too big is skipped, not part paid, and later rules still run", 100000, 100000,
			[]contracts.AllocationRule{fixed(1, 60000), fixed(2, 50000), fixed(3, 40000)},
			[]line{{60000, 100000, 60000, ok}, {50000, 40000, 0, poor}, {40000, 40000, 40000, ok}}, 100000},
		{"percentage still needs the funds when its turn comes", 100000, 100000,
			[]contracts.AllocationRule{fixed(1, 90000), pct(2, 2000)},
			[]line{{90000, 100000, 90000, ok}, {20000, 10000, 0, poor}}, 90000},
		{"percentages use base even when less is available", 100000, 30000,
			[]contracts.AllocationRule{pct(1, 2000), pct(2, 2000)},
			[]line{{20000, 30000, 20000, ok}, {20000, 10000, 0, poor}}, 20000},
		{"exact fit", 5000, 5000, []contracts.AllocationRule{fixed(1, 5000)}, []line{{5000, 5000, 5000, ok}}, 5000},
		{"largest base", math.MaxInt64 / 10000, math.MaxInt64 / 10000, []contracts.AllocationRule{pct(1, 10000)},
			[]line{{math.MaxInt64 / 10000, math.MaxInt64 / 10000, math.MaxInt64 / 10000, ok}}, math.MaxInt64 / 10000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := engine.Allocate(tt.base, tt.available, tt.rules)
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.Allocations) != len(tt.want) {
				t.Fatalf("got %d allocations, want %d", len(plan.Allocations), len(tt.want))
			}
			for i, w := range tt.want {
				a := plan.Allocations[i]
				got := line{a.Requested, a.Available, a.Amount, a.Outcome}
				if got != w || a.RuleID != tt.rules[i].RuleID {
					t.Errorf("allocation %d = %+v (rule %s), want %+v", i, got, a.RuleID, w)
				}
			}
			if plan.Allocated != tt.allocated || plan.Remaining != tt.available-tt.allocated {
				t.Errorf("allocated %d remaining %d, want %d and %d", plan.Allocated, plan.Remaining, tt.allocated, tt.available-tt.allocated)
			}
		})
	}
}

func TestAllocateRefuses(t *testing.T) {
	tests := []struct {
		name            string
		base, available int64
		rules           []contracts.AllocationRule
		want            error
	}{
		{"percentages over 100%", 100, 100, []contracts.AllocationRule{pct(1, 6000), pct(2, 4001)}, contracts.ErrRulePercentOver},
		{"negative base", -1, 0, nil, contracts.ErrInvalidInput},
		{"negative available", 0, -1, nil, contracts.ErrInvalidInput},
		{"base that would overflow", math.MaxInt64/10000 + 1, 0, nil, contracts.ErrInvalidInput},
		{"zero fixed amount", 100, 100, []contracts.AllocationRule{fixed(1, 0)}, contracts.ErrInvalidInput},
		{"negative fixed amount", 100, 100, []contracts.AllocationRule{fixed(1, -5)}, contracts.ErrInvalidInput},
		{"fixed with basis points", 100, 100, []contracts.AllocationRule{{Method: contracts.RuleFixed, Amount: 1, BasisPoints: 1}}, contracts.ErrInvalidInput},
		{"zero basis points", 100, 100, []contracts.AllocationRule{pct(1, 0)}, contracts.ErrInvalidInput},
		{"one rule over 100%", 100, 100, []contracts.AllocationRule{pct(1, 10001)}, contracts.ErrInvalidInput},
		{"percentage with an amount", 100, 100, []contracts.AllocationRule{{Method: contracts.RulePercentage, Amount: 1, BasisPoints: 1}}, contracts.ErrInvalidInput},
		{"unknown method", 100, 100, []contracts.AllocationRule{{Method: "half"}}, contracts.ErrInvalidInput},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := engine.Allocate(tt.base, tt.available, tt.rules); !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

// checkPlan holds for every valid input: nothing is made up or lost, no
// rule is part paid, a rule is skipped only when it had to be, and the
// plan never exceeds what was available.
func checkPlan(t *testing.T, base, available int64, rules []contracts.AllocationRule, plan contracts.AllocationPlan) {
	t.Helper()
	if len(plan.Allocations) != len(rules) {
		t.Fatalf("%d allocations for %d rules", len(plan.Allocations), len(rules))
	}
	left, sum := available, int64(0)
	for i, a := range plan.Allocations {
		r := rules[i]
		want := r.Amount
		if r.Method == contracts.RulePercentage {
			want = base * r.BasisPoints / 10000
		}
		if a.RuleID != r.RuleID || a.Requested != want || a.Available != left {
			t.Fatalf("allocation %d = %+v, want rule %s requesting %d with %d left", i, a, r.RuleID, want, left)
		}
		wantOutcome := ok
		switch {
		case want == 0:
			wantOutcome = zero
		case want > left:
			wantOutcome = poor
		}
		if a.Outcome != wantOutcome {
			t.Fatalf("allocation %d outcome %s, want %s", i, a.Outcome, wantOutcome)
		}
		if (a.Outcome == ok && a.Amount != a.Requested) || (a.Outcome != ok && a.Amount != 0) {
			t.Fatalf("allocation %d part paid: %+v", i, a)
		}
		left -= a.Amount
		sum += a.Amount
	}
	if plan.Allocated != sum || plan.Remaining != left || left < 0 || sum > available {
		t.Fatalf("allocated %d remaining %d; items sum to %d of %d", plan.Allocated, plan.Remaining, sum, available)
	}
}

func randomRules(rng *rand.Rand, base int64) []contracts.AllocationRule {
	n := rng.IntN(12)
	rules := make([]contracts.AllocationRule, 0, n)
	bpLeft := int64(10000)
	for i := range n {
		if rng.IntN(2) == 0 && bpLeft > 0 {
			bp := 1 + rng.Int64N(bpLeft)
			bpLeft -= bp
			rules = append(rules, pct(byte(i+1), bp))
			continue
		}
		rules = append(rules, fixed(byte(i+1), 1+rng.Int64N(base/2+1)))
	}
	return rules
}

func TestAllocateProperties(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261212, 36)) //nolint:gosec // seeded on purpose, so failures reproduce
	for range 20000 {
		base := rng.Int64N(1_000_000_000_00)
		available := base
		if rng.IntN(3) == 0 {
			available = rng.Int64N(base + 1)
		}
		rules := randomRules(rng, base)
		plan, err := engine.Allocate(base, available, rules)
		if err != nil {
			t.Fatalf("base %d available %d rules %+v: %v", base, available, rules, err)
		}
		checkPlan(t, base, available, rules, plan)
	}
}

func FuzzAllocate(f *testing.F) {
	f.Add(int64(50000000), int64(50000000), int64(2500), int64(20000000), int64(7500))
	f.Add(int64(100), int64(100), int64(3333), int64(1), int64(6667))
	f.Add(int64(0), int64(0), int64(1), int64(1), int64(1))
	f.Fuzz(func(t *testing.T, base, available, bp1, fixedAmount, bp2 int64) {
		rules := []contracts.AllocationRule{pct(1, bp1), fixed(2, fixedAmount), pct(3, bp2)}
		plan, err := engine.Allocate(base, available, rules)
		valid := base >= 0 && available >= 0 && base <= math.MaxInt64/10000 && fixedAmount >= 1 &&
			bp1 >= 1 && bp1 <= 10000 && bp2 >= 1 && bp2 <= 10000 && bp1+bp2 <= 10000
		if !valid {
			if err == nil {
				t.Fatalf("accepted base %d available %d bp %d/%d fixed %d", base, available, bp1, bp2, fixedAmount)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		checkPlan(t, base, available, rules, plan)
	})
}
