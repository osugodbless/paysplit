package beneficiary

import (
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// Admin views get the user's live beneficiaries with the account number
// masked to its last four digits.
func TestListBeneficiariesMasks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	p, other := user(), user()
	mum := e.create(p, ada("Mum"))
	gone := e.create(p, contracts.CreateBeneficiaryRequest{Name: "Old", Category: "family", BankCode: "058", AccountNumber: graceAccount})
	e.create(other, ada("Not hers"))
	if err := e.svc.Delete(t.Context(), p, gone.ID); err != nil {
		t.Fatal(err)
	}

	got, err := e.svc.ListBeneficiaries(t.Context(), p.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != mum.ID || got[0].Name != "Mum" || got[0].BankCode != "044" {
		t.Fatalf("beneficiaries %+v", got)
	}
	if got[0].AccountNumber != "******6789" || strings.Contains(got[0].AccountNumber, adaAccount[:6]) {
		t.Errorf("account number %q is not masked", got[0].AccountNumber)
	}
	if none, err := e.svc.ListBeneficiaries(t.Context(), user().UserID); err != nil || len(none) != 0 || none == nil {
		t.Errorf("no beneficiaries: %#v, %v", none, err)
	}
}
