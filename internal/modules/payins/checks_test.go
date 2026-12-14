package payins

import (
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// The batch check gives every user the answer the one-user review gives.
func TestPayinChecks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var ids []uuid.UUID
	for _, approved := range []bool{true, false} {
		for _, account := range []contracts.SalaryAccountStatus{"", contracts.SalaryAccountPending, contracts.SalaryAccountActive,
			contracts.SalaryAccountFailed, contracts.SalaryAccountClosed} {
			ids = append(ids, e.user(approved, account))
		}
	}
	got, err := e.service.PayinChecks(t.Context(), ids)
	if err != nil {
		t.Fatal(err)
	}
	eligible := 0
	for _, id := range ids {
		want, err := e.service.Eligibility(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		c := got[id]
		if c.Eligible != want.Eligible || c.KYCStatus != want.KYCStatus || c.SalaryAccountStatus != want.SalaryAccount.Status ||
			(c.Block == nil) != (want.Block == nil) || c.Block != nil && *c.Block != *want.Block {
			t.Errorf("%v: batch %+v, review %+v %+v", id, c, want.Eligible, want.Block)
		}
		if c.Eligible {
			eligible++
		}
	}
	if eligible != 1 {
		t.Errorf("%d eligible, want only the approved user with an active account", eligible)
	}
}
