package rules

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

// A split run reads the active rules and keeps them still until it commits.
func TestLockActiveRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	e.kyc.set(u, true)
	rent, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "Rent"), 100, 2))
	mum, _ := e.create(u, percent(contracts.RuleToBeneficiary, e.add(e.benefs, u, "Mum"), 1000, 1))
	e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "Draft"), 100, 1))
	e.act(u, rent.ID, "activate")
	e.act(u, mum.ID, "activate")

	err := database.NewUnitOfWork(e.pool).Do(t.Context(), func(ctx context.Context) error {
		got, err := e.svc.LockActiveRules(ctx, u)
		if err != nil {
			return err
		}
		if len(got) != 2 || got[0].ID != mum.ID || got[1].ID != rent.ID {
			t.Errorf("rules %+v, want mum then rent", got)
		}
		var free bool
		// The pool, not the transaction in ctx: another session.
		if err := e.pool.QueryRow(ctx,
			`SELECT pg_try_advisory_xact_lock(hashtextextended('rules:' || $1::text, 0))`, u).Scan(&free); err != nil {
			return err
		}
		if free {
			t.Error("another session took the rules lock while the split held it")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.LockActiveRules(t.Context(), uuid.Must(uuid.NewV7())); err != nil || len(got) != 0 {
		t.Errorf("no rules: %+v %v", got, err)
	}
}
