package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// A customer's configuration and split history on the real modules: the
// account number stays masked, paused and deleted rules are listed with
// their status, and the split still shows each rule as it ran after the
// customer changes them.
func TestAdminCustomerConfiguration(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	admin := f.adminToken("grace.config@paysplit.test")
	tok, customer := f.splitUser("ada.config@example.com")
	mum := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/beneficiaries", tok, map[string]string{"name": "Mum",
		"category": "family", "bank_code": "044", "account_number": "0123456789"}))
	car := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/wallets", tok, map[string]string{"name": "Car", "category": "travel"}))
	var mumRule, carRule string
	for _, r := range []struct {
		into           *string
		name, kind, to string
		amount         int64
		priority       int
	}{
		{&mumRule, "Mum", "beneficiary", mum, 2_000_000, 2},
		{&carRule, "Car", "wallet", car, 100_000_000, 3},
	} {
		*r.into = id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, map[string]any{"name": r.name,
			"destination_type": r.kind, "destination_id": r.to, "method": "fixed", "amount": r.amount, "priority": r.priority}))
		f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+*r.into+"/activate", tok, nil)
	}
	f.payIn(customer, "T-admin-config-1", 10_000_000, "")
	f.waitFor(`SELECT count(*) = 1 FROM reporting.transactions WHERE type = 'wallet_allocation'`)

	// The customer pauses one rule, then deletes another and its wallet.
	f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+mumRule+"/pause", tok, nil)
	f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+carRule+"/pause", tok, nil)
	f.must(http.StatusNoContent, http.MethodDelete, "/v1/rules/"+carRule, tok, nil)
	f.must(http.StatusNoContent, http.MethodDelete, "/v1/wallets/"+car, tok, nil)

	var userID string
	f.scan(`SELECT id::text FROM auth.users WHERE email = 'ada.config@example.com'`, nil, &userID)
	f.must(http.StatusForbidden, http.MethodGet, "/v1/admin/users/"+userID+"/configuration", tok, nil)
	raw := f.must(http.StatusOK, http.MethodGet, "/v1/admin/users/"+userID+"/configuration", admin, nil)
	if strings.Contains(string(raw), "0123456789") {
		t.Fatalf("full account number in %s", raw)
	}
	var cfg contracts.AdminUserConfiguration
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Customer.Email != "ada.config@example.com" || len(cfg.Wallets) != 1 || cfg.Wallets[0].Name != "Rent" ||
		cfg.Wallets[0].Balance != 3_000_000 {
		t.Errorf("customer and wallets %+v %+v", cfg.Customer, cfg.Wallets)
	}
	if len(cfg.Beneficiaries) != 1 || cfg.Beneficiaries[0].AccountNumber != "******6789" {
		t.Errorf("beneficiaries %+v", cfg.Beneficiaries)
	}
	status := map[string]string{}
	for _, r := range cfg.Rules {
		s := string(r.Status)
		if r.DeletedAt != nil {
			s = "deleted"
		}
		status[r.Name] = s
	}
	if len(cfg.Rules) != 3 || status["Rent"] != "active" || status["Mum"] != "paused" || status["Car"] != "deleted" ||
		cfg.Rules[2].Name != "Car" || cfg.Rules[2].Destination.Name != nil {
		t.Errorf("rules %v, last %+v", status, cfg.Rules[len(cfg.Rules)-1])
	}

	var splits contracts.SplitRunListResponse
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/admin/users/"+userID+"/splits", admin, nil), &splits)
	if len(splits.Runs) != 1 || splits.Runs[0].Counts.Skipped != 1 ||
		splits.Runs[0].Counts.Successful+splits.Runs[0].Counts.Pending != 2 {
		t.Fatalf("splits %+v", splits)
	}
	var detail contracts.AdminSalaryTransactionDetail
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/admin/salary-transactions/"+splits.Runs[0].IncomeID.String(),
		admin, nil), &detail)
	if detail.Split == nil || len(detail.Split.Items) != 3 {
		t.Fatalf("detail %+v", detail)
	}
	skipped := detail.Split.Items[2]
	if skipped.RuleName != "Car" || skipped.DestinationName != "Car" || skipped.Status != "skipped" ||
		skipped.SkipReason == nil || *skipped.SkipReason != "insufficient_funds" || detail.Split.Items[1].RuleName != "Mum" {
		t.Errorf("history changed with the rules: %+v", detail.Split.Items)
	}
}
