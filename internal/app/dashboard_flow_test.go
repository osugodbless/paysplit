package app

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func (f *flow) dashboard(tok string) contracts.DashboardResponse {
	f.t.Helper()
	var d contracts.DashboardResponse
	if err := json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/dashboard?month=2026-12", tok, nil), &d); err != nil {
		f.t.Fatal(err)
	}
	return d
}

func prompted(d contracts.DashboardResponse, code string) bool {
	return slices.ContainsFunc(d.Prompts, func(p contracts.DashboardPrompt) bool { return p.Code == code })
}

// The dashboard agrees with the ledger: what arrived, what the split moved,
// what is still in flight and what is left, on the real modules.
func TestDashboardAgreesWithTheLedger(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	tok, customer := f.verifiedUser("amaka.dashboard@example.com")
	rent := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/wallets", tok, map[string]string{"name": "Rent", "category": "rent"}))
	mum := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/beneficiaries", tok, map[string]string{"name": "Mum",
		"category": "family", "bank_code": "044", "account_number": "0123456789"}))
	for _, body := range []map[string]any{
		{"name": "Mum", "destination_type": "beneficiary", "destination_id": mum, "method": "fixed", "amount": 2_000_000, "priority": 1},
		{"name": "Rent", "destination_type": "wallet", "destination_id": rent, "method": "fixed", "amount": 3_000_000, "priority": 2},
	} {
		r := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, body))
		f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+r+"/activate", tok, nil)
	}
	f.must(http.StatusOK, http.MethodPatch, "/v1/me", tok, map[string]int{"salary_day": 25})
	f.payIn(customer, "T-dash-1", 10_000_000, "")
	f.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'submitted'`)

	d := f.dashboard(tok)
	if d.SalaryReceived != 10_000_000 || d.AllocatedToWallets != 3_000_000 || d.SentToBeneficiaries != 0 ||
		d.TotalAllocated != 3_000_000 || d.PendingTransfers != 2_000_000 || d.PendingTransfersCount != 1 {
		t.Errorf("after the split %+v", d)
	}
	salary, wallet := f.balance(tok, "/v1/salary-account"), f.balance(tok, "/v1/wallets/"+rent)
	if d.RemainingSalary != salary || salary != 5_000_000 || d.SalaryAccount.Balance != salary ||
		d.WalletTotal != wallet || wallet != 3_000_000 || len(d.Wallets) != 1 || d.Wallets[0].Balance != wallet {
		t.Errorf("balances: dashboard %d/%d, ledger %d/%d", d.RemainingSalary, d.WalletTotal, salary, wallet)
	}
	if d.SalaryAccount.Status != contracts.SalaryAccountActive || d.SalaryAccount.AccountNumber == nil {
		t.Errorf("salary account %+v", d.SalaryAccount)
	}
	if d.Expected.SalaryDate == nil || d.Expected.SplitDate == nil || *d.Expected.SplitDate != *d.Expected.SalaryDate {
		t.Errorf("expected %+v", d.Expected)
	}
	if d.RunNow.Available || len(d.Prompts) != 0 || len(d.RecentActivity) != 3 {
		t.Errorf("run now %+v, prompts %+v, recent %d", d.RunNow, d.Prompts, len(d.RecentActivity))
	}

	var ref string
	f.scan(`SELECT reference FROM transfers.transfers`, nil, &ref)
	f.payments.SetTransferStatus(ref, "success")
	f.must(http.StatusOK, http.MethodPost, "/v1/webhooks/paystack", "",
		map[string]any{"event": "transfer.success", "data": map[string]any{"reference": ref, "status": "success", "amount": 2_000_000}})
	f.waitFor(`SELECT status = 'successful' FROM reporting.transactions WHERE type = 'beneficiary_transfer'`)
	if d = f.dashboard(tok); d.SalaryReceived != 10_000_000 || d.SentToBeneficiaries != 2_000_000 ||
		d.TotalAllocated != 5_000_000 || d.PendingTransfers != 0 || d.RemainingSalary != 5_000_000 {
		t.Errorf("after the transfer %+v", d)
	}
}

// Salary that arrived before any rule was active waits for Run Now, and the
// dashboard offers it once a rule is.
func TestDashboardOffersRunNow(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	tok, customer := f.verifiedUser("bisi.dashboard@example.com")
	f.payIn(customer, "T-dash-2", 10_000_000, "")
	d := f.dashboard(tok)
	if d.RunNow.Available || d.RunNow.UnsplitIncomes != 1 || !prompted(d, "create_split_rule") || !prompted(d, "set_salary_day") ||
		d.Expected.SalaryDate != nil || d.Expected.SplitDate != nil || d.SalaryReceived != 10_000_000 || d.TotalAllocated != 0 {
		t.Errorf("before a rule %+v", d)
	}
	rent := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/wallets", tok, map[string]string{"name": "Rent", "category": "rent"}))
	r := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, map[string]any{"name": "Rent",
		"destination_type": "wallet", "destination_id": rent, "method": "fixed", "amount": 3_000_000, "priority": 1}))
	f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+r+"/activate", tok, nil)
	if d = f.dashboard(tok); !d.RunNow.Available || d.RunNow.UnsplitIncomes != 1 || !prompted(d, "run_now") ||
		prompted(d, "create_split_rule") {
		t.Errorf("with a rule %+v", d)
	}
}

func TestDashboardPromptsANewUser(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	email := "chidi.dashboard@example.com"
	f.must(http.StatusAccepted, http.MethodPost, "/v1/auth/signup", "", map[string]string{"first_name": "Chidi", "last_name": "Okafor",
		"email": email, "password": "correct-horse-battery", "confirm_password": "correct-horse-battery"})
	f.exec(`UPDATE auth.users SET email_verified_at = now() WHERE email = $1`, email)
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodPost, "/v1/auth/login", "",
		map[string]string{"email": email, "password": "correct-horse-battery"}), &tok)
	d := f.dashboard(tok.AccessToken)
	var codes []string
	for _, p := range d.Prompts {
		codes = append(codes, p.Code)
	}
	if !slices.Equal(codes, []string{"complete_profile", "verify_identity", "set_salary_day", "create_split_rule"}) ||
		d.SalaryAccount.Status != contracts.SalaryAccountNotStarted || d.RunNow.Available || d.SalaryReceived != 0 {
		t.Errorf("new user %v %+v", codes, d)
	}
	if c, _ := f.do(http.MethodGet, "/v1/dashboard", "", nil); c != http.StatusUnauthorized {
		t.Errorf("no token: %d", c)
	}
}
