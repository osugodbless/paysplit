package rules

import (
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// Admin views see every rule with its status: live ones in execution
// order, then deleted ones, most recently deleted first, whose
// destination may be gone.
func TestAllRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	p := contracts.Principal{UserID: u}
	late, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "Late"), 100, 5))
	paused, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "Paused"), 100, 1))
	e.setStatus(contracts.RulePaused, paused.ID)
	firstGone, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "First gone"), 100, 1))
	carWallet := e.add(e.wallets, u, "Car")
	lastGone, _ := e.create(u, fixed(contracts.RuleToWallet, carWallet, 100, 9))
	e.create(uuid.Must(uuid.NewV7()), fixed(contracts.RuleToWallet, e.add(e.wallets, u, "Other"), 100, 1))
	for _, id := range []uuid.UUID{firstGone.ID, lastGone.ID} {
		e.clock.Advance(1_000_000_000)
		if err := e.svc.Delete(t.Context(), p, id); err != nil {
			t.Fatal(err)
		}
	}
	e.remove(e.wallets, carWallet)

	got, err := e.svc.AllRules(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	want := []uuid.UUID{paused.ID, late.ID, lastGone.ID, firstGone.ID}
	if len(got) != len(want) {
		t.Fatalf("got %d rules, want %d", len(got), len(want))
	}
	for i, r := range got {
		if r.ID != want[i] {
			t.Errorf("rule %d is %s, want %s", i, r.Name, want[i])
		}
	}
	if got[0].Status != contracts.RulePaused || got[0].DeletedAt != nil || got[1].DeletedAt != nil {
		t.Errorf("live rules %+v %+v", got[0], got[1])
	}
	if got[2].DeletedAt == nil || got[3].DeletedAt == nil || !got[2].DeletedAt.After(*got[3].DeletedAt) {
		t.Errorf("deleted rules %+v %+v", got[2], got[3])
	}
	if got[2].Destination.Name != nil || got[3].Destination.Name == nil || *got[3].Destination.Name != "First gone" {
		t.Errorf("destination names %v %v", got[2].Destination.Name, got[3].Destination.Name)
	}
	if none, err := e.svc.AllRules(t.Context(), uuid.Must(uuid.NewV7())); err != nil || none == nil || len(none) != 0 {
		t.Errorf("no rules: %#v, %v", none, err)
	}
}
