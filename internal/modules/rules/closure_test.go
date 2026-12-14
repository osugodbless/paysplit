package rules

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/test/fakes"
)

// Closing the account pauses its active rules and keeps every rule.
func TestRulesPausedOnClosure(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	draft, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "A"), 100, 1))
	active, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "B"), 100, 2))
	active2, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "C"), 100, 3))
	paused, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "D"), 100, 4))
	othersRule, _ := e.create(other, fixed(contracts.RuleToWallet, e.add(e.wallets, other, "E"), 100, 1))
	e.setStatus(contracts.RuleActive, active.ID, active2.ID, othersRule.ID)
	e.setStatus(contracts.RulePaused, paused.ID)
	*e.auditor = fakes.Auditor{}

	e.clock.Advance(time.Hour)
	c := contracts.AccountClosure{UserID: u, ActorType: contracts.ActorUser, ActorID: u, At: e.clock.Now()}
	if err := database.NewUnitOfWork(e.pool).Do(t.Context(), func(ctx context.Context) error {
		return e.svc.OnAccountClosed(ctx, c)
	}); err != nil {
		t.Fatal(err)
	}

	for query, want := range map[string][]uuid.UUID{
		"?status=active": nil,
		"?status=paused": {active.ID, active2.ID, paused.ID},
		"?status=draft":  {draft.ID},
	} {
		if got := e.listIDs(u, query); !sameOrder(got, want) {
			t.Errorf("%s: %v, want %v", query, got, want)
		}
	}
	if got := e.listIDs(other, "?status=active"); !sameOrder(got, []uuid.UUID{othersRule.ID}) {
		t.Errorf("another user's rule changed: %v", got)
	}
	var audited []uuid.UUID
	for _, ev := range e.auditor.Events() {
		if ev.Action != "rule.paused" || ev.ActorType != contracts.ActorUser || ev.ActorID != u ||
			ev.Metadata["reason"] != "account_closed" || ev.Metadata["from"] != "active" {
			t.Errorf("audit %+v", ev)
		}
		audited = append(audited, ev.EntityID)
	}
	slices.SortFunc(audited, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	if !slices.Equal(audited, []uuid.UUID{active.ID, active2.ID}) {
		t.Errorf("audited %v", audited)
	}
	rules, err := e.svc.LockActiveRules(t.Context(), u)
	if err != nil || len(rules) != 0 {
		t.Errorf("a split would still run %d rules: %v", len(rules), err)
	}
}
