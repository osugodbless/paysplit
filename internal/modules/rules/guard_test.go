package rules

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

func TestDeleteGuards(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	e.kyc.set(u, true)
	ctx := t.Context()

	w := e.add(e.wallets, u, "Rent")
	b := e.add(e.benefs, u, "Mum")
	wr, _ := e.create(u, fixed(contracts.RuleToWallet, w, 100, 1))
	br, _ := e.create(u, fixed(contracts.RuleToBeneficiary, b, 100, 1))
	free := e.add(e.wallets, u, "Free")

	check := func(name string, wantWallet, wantBenef error) {
		t.Helper()
		if err := e.svc.CheckWalletDelete(ctx, u, w); !errors.Is(err, wantWallet) || (wantWallet == nil && err != nil) {
			t.Errorf("%s: wallet: %v, want %v", name, err, wantWallet)
		}
		if err := e.svc.CheckBeneficiaryDelete(ctx, u, b); !errors.Is(err, wantBenef) || (wantBenef == nil && err != nil) {
			t.Errorf("%s: beneficiary: %v, want %v", name, err, wantBenef)
		}
	}

	check("drafts", nil, nil)
	e.act(u, wr.ID, "activate")
	e.act(u, br.ID, "activate")
	check("active", contracts.ErrWalletInUse, contracts.ErrBeneficiaryInUse)
	e.act(u, wr.ID, "pause")
	e.act(u, br.ID, "pause")
	check("paused", nil, nil)
	e.act(u, wr.ID, "resume")
	e.do(http.MethodDelete, "/v1/rules/"+wr.ID.String(), u, nil)
	if err := e.svc.CheckWalletDelete(ctx, u, w); err != nil {
		t.Errorf("deleted rule: %v", err)
	}
	if err := e.svc.CheckWalletDelete(ctx, u, free); err != nil {
		t.Errorf("no rule: %v", err)
	}
	if err := e.svc.CheckBeneficiaryDelete(ctx, other, b); err != nil {
		t.Errorf("someone else's id: %v", err)
	}
}

// The guard runs inside the deleting module's transaction and holds the
// rules lock until that transaction ends, so no activation can slip in
// between the check and the delete.
func TestDeleteGuardHoldsTheRulesLock(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	e.kyc.set(u, true)
	w := e.add(e.wallets, u, "Rent")
	rule, _ := e.create(u, fixed(contracts.RuleToWallet, w, 100, 1))

	err := database.NewUnitOfWork(e.pool).Do(t.Context(), func(ctx context.Context) error {
		if err := e.svc.CheckWalletDelete(ctx, u, w); err != nil {
			return err
		}
		var got bool
		// The pool, not the transaction in ctx: another session.
		if err := e.pool.QueryRow(ctx,
			`SELECT pg_try_advisory_xact_lock(hashtextextended('rules:' || $1::text, 0))`, u).Scan(&got); err != nil {
			return err
		}
		if got {
			t.Error("another session took the rules lock during the delete")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, r := e.act(u, rule.ID, "activate"); r.status != http.StatusOK {
		t.Errorf("activate after the delete ended: %d %s", r.status, r.code)
	}
}
