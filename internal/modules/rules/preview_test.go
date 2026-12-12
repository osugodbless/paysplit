package rules

import (
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// allocator records what the rules module asks the split engine and
// answers with a plan built from plan, or err.
type allocator struct {
	mu        sync.Mutex
	base      int64
	available int64
	rules     []contracts.AllocationRule
	plan      func([]contracts.AllocationRule) contracts.AllocationPlan
	err       error
}

func (a *allocator) allocate(base, available int64, rules []contracts.AllocationRule) (contracts.AllocationPlan, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.base, a.available, a.rules = base, available, rules
	if a.err != nil {
		return contracts.AllocationPlan{}, a.err
	}
	return a.plan(rules), nil
}

func TestPreview(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	rent, _ := e.create(u, percent(contracts.RuleToWallet, e.add(e.wallets, u, "Rent"), 2500, 2))
	e.clock.Advance(time.Minute)
	mum, _ := e.create(u, fixed(contracts.RuleToBeneficiary, e.add(e.benefs, u, "Mum"), 7_000_000, 1))
	e.clock.Advance(time.Minute)
	draft, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "Travel"), 1_000_000, 3))
	paused, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "Old"), 1_000_000, 1))
	e.create(uuid.Must(uuid.NewV7()), fixed(contracts.RuleToWallet, e.add(e.wallets, u, "X"), 100, 1))
	if _, err := e.pool.Exec(t.Context(), `UPDATE rules.split_rules SET status = 'active' WHERE id = ANY($1)`,
		[]uuid.UUID{rent.ID, mum.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(t.Context(), `UPDATE rules.split_rules SET status = 'paused' WHERE id = $1`, paused.ID); err != nil {
		t.Fatal(err)
	}
	// The second rule is skipped so both outcomes map through.
	e.alloc.plan = func(rules []contracts.AllocationRule) contracts.AllocationPlan {
		p := contracts.AllocationPlan{Remaining: 10_000_000}
		for i, r := range rules {
			a := contracts.Allocation{RuleID: r.RuleID, Requested: int64(100 + i), Available: int64(200 + i), Amount: int64(100 + i),
				Outcome: contracts.AllocationAllocated}
			if i == 1 {
				a.Amount, a.Outcome = 0, contracts.AllocationSkippedInsufficientFunds
			}
			p.Allocated += a.Amount
			p.Allocations = append(p.Allocations, a)
		}
		return p
	}

	preview := func(body contracts.RulePreviewRequest) contracts.RulePreviewResponse {
		t.Helper()
		r := e.do(http.MethodPost, "/v1/rules/preview", u, body)
		var out contracts.RulePreviewResponse
		if r.status != http.StatusOK || json.Unmarshal(r.raw, &out) != nil {
			t.Fatalf("preview %+v: %d %s", body, r.status, r.code)
		}
		return out
	}

	out := preview(contracts.RulePreviewRequest{Amount: 50_000_000})
	want := []contracts.AllocationRule{
		{RuleID: mum.ID, Method: contracts.RuleFixed, Amount: 7_000_000},
		{RuleID: rent.ID, Method: contracts.RulePercentage, BasisPoints: 2500},
	}
	if e.alloc.base != 50_000_000 || e.alloc.available != 50_000_000 || len(e.alloc.rules) != 2 ||
		e.alloc.rules[0] != want[0] || e.alloc.rules[1] != want[1] {
		t.Fatalf("engine asked base %d available %d rules %+v", e.alloc.base, e.alloc.available, e.alloc.rules)
	}
	if out.Amount != 50_000_000 || out.Allocated != 100 || out.Remaining != 10_000_000 || len(out.Lines) != 2 {
		t.Fatalf("preview %+v", out)
	}
	first, second := out.Lines[0], out.Lines[1]
	if first.Rule.ID != mum.ID || *first.Rule.Destination.Name != "Mum" || first.Rule.Status != contracts.RuleActive ||
		first.Requested != 100 || first.Available != 200 || first.Amount != 100 || first.Outcome != contracts.AllocationAllocated {
		t.Errorf("first line %+v", first)
	}
	if second.Rule.ID != rent.ID || second.Amount != 0 || second.Requested != 101 || second.Outcome != contracts.AllocationSkippedInsufficientFunds {
		t.Errorf("second line %+v", second)
	}

	out = preview(contracts.RulePreviewRequest{Amount: 1, IncludeDrafts: true})
	if len(e.alloc.rules) != 3 || e.alloc.rules[2].RuleID != draft.ID || len(out.Lines) != 3 || out.Lines[2].Rule.Status != contracts.RuleDraft {
		t.Errorf("with drafts: asked %+v, got %+v", e.alloc.rules, out.Lines)
	}

	// No rules to run: an empty plan, not null.
	r := e.do(http.MethodPost, "/v1/rules/preview", uuid.Must(uuid.NewV7()), contracts.RulePreviewRequest{Amount: 500})
	if r.status != http.StatusOK || !json.Valid(r.raw) || string(r.raw) == "" {
		t.Fatalf("no rules: %d", r.status)
	}
	var empty map[string]json.RawMessage
	_ = json.Unmarshal(r.raw, &empty)
	if string(empty["lines"]) != "[]" {
		t.Errorf("no rules: lines %s", empty["lines"])
	}
}

func TestPreviewRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	e.alloc.plan = func([]contracts.AllocationRule) contracts.AllocationPlan { return contracts.AllocationPlan{} }
	tests := []struct {
		name   string
		body   any
		status int
		code   string
	}{
		{"zero amount", map[string]int64{"amount": 0}, http.StatusBadRequest, "invalid_input"},
		{"negative amount", map[string]int64{"amount": -5}, http.StatusBadRequest, "invalid_input"},
		{"amount over the cap", map[string]int64{"amount": 100_000_000_001}, http.StatusBadRequest, "invalid_input"},
		{"amount as a decimal", map[string]any{"amount": 500.5}, http.StatusBadRequest, "malformed_body"},
		{"unknown field", map[string]any{"amount": 500, "include_paused": true}, http.StatusBadRequest, "malformed_body"},
	}
	for _, tt := range tests {
		if r := e.do(http.MethodPost, "/v1/rules/preview", u, tt.body); r.status != tt.status || r.code != tt.code {
			t.Errorf("%s: %d %s, want %d %s", tt.name, r.status, r.code, tt.status, tt.code)
		}
	}
}

func TestPreviewEngineFaults(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	rule, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "A"), 100, 1))
	ctx, p := t.Context(), contracts.Principal{UserID: u}
	req := contracts.RulePreviewRequest{Amount: 500, IncludeDrafts: true}

	e.alloc.err = contracts.ErrRulePercentOver
	if _, err := e.svc.Preview(ctx, p, req); !errors.Is(err, contracts.ErrRulePercentOver) {
		t.Errorf("engine refusal: %v", err)
	}
	e.alloc.err = nil
	e.alloc.plan = func([]contracts.AllocationRule) contracts.AllocationPlan { return contracts.AllocationPlan{} }
	if _, err := e.svc.Preview(ctx, p, req); err == nil || contracts.KindOf(err) != nil {
		t.Errorf("missing allocation: %v", err)
	}
	e.alloc.plan = func([]contracts.AllocationRule) contracts.AllocationPlan {
		return contracts.AllocationPlan{Allocations: []contracts.Allocation{{RuleID: uuid.Must(uuid.NewV7())}}}
	}
	if _, err := e.svc.Preview(ctx, p, req); err == nil || contracts.KindOf(err) != nil {
		t.Errorf("allocation for another rule (%s): %v", rule.ID, err)
	}
}
