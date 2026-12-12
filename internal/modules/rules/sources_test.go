package rules

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestDestinationRuleLinks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	e.kyc.set(u, true)
	ctx := t.Context()
	w, b, bare := e.add(e.wallets, u, "Rent"), e.add(e.benefs, u, "Mum"), e.add(e.wallets, u, "Bare")
	wr, _ := e.create(u, fixed(contracts.RuleToWallet, w, 5_000_000, 2))
	br, _ := e.create(u, percent(contracts.RuleToBeneficiary, b, 2500, 4))
	e.act(u, wr.ID, "activate")

	got, err := e.svc.RuleForWallet(ctx, u, w)
	want := &contracts.RuleRef{ID: wr.ID, Name: "Rule", Status: contracts.RuleActive, Method: contracts.RuleFixed,
		Amount: ptr[int64](5_000_000), Priority: 2}
	if err != nil || !sameRef(got, want) {
		t.Errorf("wallet: %+v %v, want %+v", got, err, want)
	}
	got, err = e.svc.RuleForBeneficiary(ctx, u, b)
	want = &contracts.RuleRef{ID: br.ID, Name: "Rule", Status: contracts.RuleDraft, Method: contracts.RulePercentage,
		BasisPoints: ptr(2500), Priority: 4}
	if err != nil || !sameRef(got, want) {
		t.Errorf("beneficiary: %+v %v, want %+v", got, err, want)
	}

	// No rule, someone else's destination, the wrong kind, or a deleted
	// rule: nothing linked.
	for name, f := range map[string]func() (*contracts.RuleRef, error){
		"no rule":               func() (*contracts.RuleRef, error) { return e.svc.RuleForWallet(ctx, u, bare) },
		"someone else's":        func() (*contracts.RuleRef, error) { return e.svc.RuleForWallet(ctx, other, w) },
		"beneficiary as wallet": func() (*contracts.RuleRef, error) { return e.svc.RuleForWallet(ctx, u, b) },
	} {
		if got, err := f(); got != nil || err != nil {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	e.do(http.MethodDelete, "/v1/rules/"+br.ID.String(), u, nil)
	if got, err := e.svc.RuleForBeneficiary(ctx, u, b); got != nil || err != nil {
		t.Errorf("deleted rule: %+v %v", got, err)
	}

	// The check a form opened from the wallet makes carries the same view.
	r := e.do(http.MethodGet, "/v1/rules/destination?type=wallet&id="+w.String(), u, nil)
	var check contracts.RuleDestinationCheck
	_ = json.Unmarshal(r.raw, &check)
	if r.status != http.StatusOK || check.CanCreate || check.Rule == nil || check.Rule.Status != contracts.RuleActive ||
		check.Rule.Amount == nil || *check.Rule.Amount != 5_000_000 {
		t.Errorf("destination check: %d %+v", r.status, check.Rule)
	}
}

func sameRef(a, b *contracts.RuleRef) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
