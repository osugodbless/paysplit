package e2e

import (
	"net/http"
	"testing"
)

// Without identity verification no money path opens, whatever the
// customer, an admin or a crafted request tries.
func TestKYCGateCannotBeBypassed(t *testing.T) {
	t.Parallel()
	s := newSuite(t)
	eve := s.signUp("Eve", "Impostor")
	rent := s.wallet(eve, "Rent")
	var draft struct {
		ID string `json:"id"`
	}
	s.must(http.StatusCreated, http.MethodPost, "/v1/rules", eve.token, map[string]any{"name": "Rent",
		"destination_type": "wallet", "destination_id": rent, "method": "fixed", "amount": 100, "priority": 1}, &draft)

	refused := func(name string, r reply, status int, code string) {
		t.Helper()
		if r.status != status || r.code != code {
			t.Errorf("%s: %d %q, want %d %q", name, r.status, r.code, status, code)
		}
	}
	refused("open a salary account", s.request(http.MethodPost, "/v1/salary-account", eve.token, "", nil), http.StatusForbidden, "kyc_required")
	refused("activate a rule", s.request(http.MethodPost, "/v1/rules/"+draft.ID+"/activate", eve.token, "", nil), http.StatusForbidden, "kyc_required")
	refused("run now", s.request(http.MethodGet, "/v1/splits/run-now", eve.token, "", nil), http.StatusForbidden, "kyc_required")
	refused("admin pay-in", s.request(http.MethodPost, "/v1/admin/payins", s.adminToken(), "payin-eve",
		map[string]any{"user_id": eve.id, "amount": 10_000_000}), http.StatusUnprocessableEntity, "payin_kyc_required")

	// Fields the client may not set are rejected, not ignored.
	refused("set own KYC status", s.request(http.MethodPost, "/v1/kyc/identity", eve.token, "",
		map[string]any{"method": "bvn", "number": "22200000051", "status": "approved"}), http.StatusBadRequest, "malformed_body")
	refused("set own role", s.request(http.MethodPatch, "/v1/me", eve.token, "", map[string]any{"role": "admin"}),
		http.StatusBadRequest, "malformed_body")

	// The provider's record doesn't match her name: still not verified.
	s.request(http.MethodPost, "/v1/kyc/identity", eve.token, "", map[string]any{"method": "bvn", "number": "22200000051"})
	var kyc struct {
		Status string `json:"status"`
	}
	s.must(http.StatusOK, http.MethodGet, "/v1/kyc/status", eve.token, nil, &kyc)
	if kyc.Status == "approved" {
		t.Fatalf("a mismatched identity was approved")
	}
	refused("open after a failed check", s.request(http.MethodPost, "/v1/salary-account", eve.token, "", nil), http.StatusForbidden, "kyc_required")

	// Someone else's verified BVN can't verify a second account.
	s.verified("Ada", "22200000052")
	mallory := s.signUp("Mallory", "Lovelace")
	refused("reuse a verified BVN", s.request(http.MethodPost, "/v1/kyc/identity", mallory.token, "",
		map[string]any{"method": "bvn", "number": "22200000052"}), http.StatusConflict, "identity_in_use")

	// A pay-in for a customer code Paystack doesn't tie to a salary account
	// records nothing.
	s.payments.AddPayment(paymentFor(s, customer{code: "CUS_unknown"}, "T-kyc-1", 5_000_000))
	s.webhook("charge.success", map[string]any{"reference": "T-kyc-1", "amount": 5_000_000})
	s.settled("T-kyc-1")

	var accounts, active, incomes, payins int
	s.scan(`SELECT count(*) FROM salary.accounts WHERE user_id IN ($1, $2)`, []any{eve.id, mallory.id}, &accounts)
	s.scan(`SELECT count(*) FROM rules.split_rules WHERE user_id = $1 AND status = 'active'`, []any{eve.id}, &active)
	s.scan(`SELECT count(*) FROM salary.incomes`, nil, &incomes)
	s.scan(`SELECT count(*) FROM payins.payins`, nil, &payins)
	if accounts != 0 || active != 0 || incomes != 0 || payins != 0 {
		t.Errorf("gate leaked: %d accounts, %d active rules, %d incomes, %d pay-ins", accounts, active, incomes, payins)
	}
}
