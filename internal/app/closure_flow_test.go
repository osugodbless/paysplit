package app

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// recordCounts counts the rows that make up a user's financial history.
func (f *flow) recordCounts(email string) []int {
	f.t.Helper()
	var userID string
	f.scan(`SELECT id::text FROM auth.users WHERE email = $1`, []any{email}, &userID)
	queries := []string{
		`SELECT count(*) FROM salary.incomes WHERE user_id = $1`,
		`SELECT count(*) FROM splits.runs WHERE user_id = $1`,
		`SELECT count(*) FROM splits.run_items i JOIN splits.runs r ON r.id = i.run_id WHERE r.user_id = $1`,
		`SELECT count(*) FROM transfers.transfers WHERE user_id = $1`,
		`SELECT count(*) FROM reporting.transactions WHERE user_id = $1`,
		`SELECT count(*) FROM rules.split_rules WHERE user_id = $1`,
		`SELECT count(*) FROM ledger.entries e JOIN ledger.accounts a ON a.id = e.account_id WHERE a.owner_id = $1`,
	}
	out := make([]int, len(queries))
	for i, q := range queries {
		f.scan(q, []any{userID}, &out[i])
	}
	return out
}

func (f *flow) closureStatus(tok string) contracts.ClosureStatusResponse {
	f.t.Helper()
	var out contracts.ClosureStatusResponse
	if err := json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/me/closure", tok, nil), &out); err != nil {
		f.t.Fatal(err)
	}
	return out
}

// Closing an account on the real modules: it is refused, with nothing
// changed, while money or a transfer is outstanding; once everything has
// settled it closes, and every financial record is kept.
func TestAccountClosureKeepsHistory(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	const email = "ada.closure@example.com"
	tok, customer := f.verifiedUser(email)
	mum := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/beneficiaries", tok, map[string]string{"name": "Mum",
		"category": "family", "bank_code": "044", "account_number": "0123456789"}))
	rule := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, map[string]any{"name": "Mum",
		"destination_type": "beneficiary", "destination_id": mum, "method": "fixed", "amount": 10_000_000, "priority": 1}))
	f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+rule+"/activate", tok, nil)
	f.payIn(customer, "T-closure-1", 10_000_000, "")
	f.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'submitted'`)

	status := f.closureStatus(tok)
	codes := make([]string, 0, len(status.Blockers))
	for _, b := range status.Blockers {
		codes = append(codes, b.Code)
	}
	if status.CanClose || !slices.Equal(codes, []string{contracts.BlockerMoneyLeft, contracts.BlockerTransfersPending}) ||
		status.Blockers[0].Message != "₦100,000.00 is still held for you. Contact support to close an account that holds money." {
		t.Fatalf("while the payout is on its way: %+v", status)
	}
	before := f.recordCounts(email)
	f.must(http.StatusUnprocessableEntity, http.MethodPost, "/v1/me/close", tok, map[string]string{"current_password": "correct-horse-battery"})
	// The refusal rolled back what the other modules had closed.
	var closed bool
	var salaryStatus, ruleStatus string
	f.scan(`SELECT closed_at IS NOT NULL FROM auth.users WHERE email = $1`, []any{email}, &closed)
	f.scan(`SELECT a.status FROM salary.accounts a JOIN auth.users u ON u.id = a.user_id WHERE u.email = $1`, []any{email}, &salaryStatus)
	f.scan(`SELECT status FROM rules.split_rules WHERE id = $1`, []any{rule}, &ruleStatus)
	if closed || salaryStatus != "active" || ruleStatus != "active" {
		t.Fatalf("a refused closure changed: closed %v, salary %s, rule %s", closed, salaryStatus, ruleStatus)
	}
	f.must(http.StatusOK, http.MethodGet, "/v1/me", tok, nil)
	if after := f.recordCounts(email); !slices.Equal(after, before) {
		t.Errorf("a refused closure changed the records: %v, then %v", before, after)
	}

	var ref string
	f.scan(`SELECT reference FROM transfers.transfers`, nil, &ref)
	f.payments.SetTransferStatus(ref, "success")
	f.must(http.StatusOK, http.MethodPost, "/v1/webhooks/paystack", "",
		map[string]any{"event": "transfer.success", "data": map[string]any{"reference": ref, "status": "success", "amount": 10_000_000}})
	f.waitFor(`SELECT status = 'successful' FROM reporting.transactions WHERE type = 'beneficiary_transfer'`)
	if status = f.closureStatus(tok); !status.CanClose || len(status.Blockers) != 0 {
		t.Fatalf("once settled: %+v", status)
	}
	before = f.recordCounts(email)

	f.must(http.StatusBadRequest, http.MethodPost, "/v1/me/close", tok, map[string]string{"current_password": "wrong-horse-battery"})
	f.must(http.StatusNoContent, http.MethodPost, "/v1/me/close", tok, map[string]string{"current_password": "correct-horse-battery"})

	f.must(http.StatusUnauthorized, http.MethodGet, "/v1/me", tok, nil)
	f.must(http.StatusForbidden, http.MethodPost, "/v1/auth/login", "", map[string]string{"email": email, "password": "correct-horse-battery"})
	f.must(http.StatusUnauthorized, http.MethodPost, "/v1/auth/login", "", map[string]string{"email": email, "password": "wrong-horse-battery"})
	var deactivationQueued bool
	f.scan(`SELECT a.status, a.next_deactivation_at IS NOT NULL FROM salary.accounts a JOIN auth.users u ON u.id = a.user_id
		WHERE u.email = $1`, []any{email}, &salaryStatus, &deactivationQueued)
	f.scan(`SELECT status FROM rules.split_rules WHERE id = $1`, []any{rule}, &ruleStatus)
	if salaryStatus != "closed" || !deactivationQueued || ruleStatus != "paused" {
		t.Errorf("after closing: salary %s (deactivation queued %v), rule %s", salaryStatus, deactivationQueued, ruleStatus)
	}
	if after := f.recordCounts(email); !slices.Equal(after, before) {
		t.Errorf("records before %v, after %v", before, after)
	}

	// Salary that still arrives before the bank deactivates the account is
	// recorded, and not split.
	f.payIn(customer, "T-closure-late", 50_000, "")
	var runs int
	f.scan(`SELECT count(*) FROM splits.runs r JOIN auth.users u ON u.id = r.user_id WHERE u.email = $1`, []any{email}, &runs)
	if runs != before[1] {
		t.Errorf("a split ran on a closed account: %d runs, want %d", runs, before[1])
	}
}

// An admin closes an account that still holds money, which stays frozen
// until the account reopens; reopening restores sign-in and the money, with
// the rules left for the user to resume.
func TestAdminCloseAndReopen(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	const email = "ada.forceclose@example.com"
	admin := f.adminToken("grace.forceclose@paysplit.test")
	tok, customer := f.splitUser(email)
	f.payIn(customer, "T-force-1", 10_000_000, "")
	f.waitFor(`SELECT count(*) = 1 FROM reporting.transactions WHERE type = 'wallet_allocation'`)
	var userID, rule string
	f.scan(`SELECT id::text FROM auth.users WHERE email = $1`, []any{email}, &userID)
	f.scan(`SELECT id::text FROM rules.split_rules WHERE user_id = $1`, []any{userID}, &rule)
	path := "/v1/admin/users/" + userID
	salaryBefore := f.balance(tok, "/v1/salary-account")

	f.must(http.StatusUnprocessableEntity, http.MethodPost, "/v1/me/close", tok, map[string]string{"current_password": "correct-horse-battery"})
	var status contracts.AdminClosureResponse
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, path+"/closure", admin, nil), &status)
	if status.Closed || len(status.Blockers) != 1 || status.Blockers[0].Code != contracts.BlockerMoneyLeft {
		t.Fatalf("before: %+v", status)
	}
	before := f.recordCounts(email)
	action := map[string]string{"reason": "Customer asked by phone to close.", "current_password": "correct-horse-battery"}
	f.must(http.StatusForbidden, http.MethodPost, path+"/close", tok, action)
	f.must(http.StatusNoContent, http.MethodPost, path+"/close", admin, action)
	f.must(http.StatusConflict, http.MethodPost, path+"/close", admin, action)

	f.must(http.StatusUnauthorized, http.MethodGet, "/v1/me", tok, nil)
	f.must(http.StatusForbidden, http.MethodPost, "/v1/auth/login", "", map[string]string{"email": email, "password": "correct-horse-battery"})
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, path+"/closure", admin, nil), &status)
	if !status.Closed || status.ClosedAt == nil {
		t.Errorf("after closing: %+v", status)
	}
	f.payIn(customer, "T-force-late", 50_000, "")
	if after := f.recordCounts(email); after[0] != before[0]+1 || after[1] != before[1] {
		t.Errorf("records before %v, after the late pay-in %v", before, after)
	}

	f.must(http.StatusNoContent, http.MethodPost, path+"/reopen", admin, action)
	f.must(http.StatusConflict, http.MethodPost, path+"/reopen", admin, action)
	var login struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodPost, "/v1/auth/login", "",
		map[string]string{"email": email, "password": "correct-horse-battery"}), &login)
	var salaryStatus, ruleStatus string
	f.scan(`SELECT status FROM salary.accounts WHERE user_id = $1`, []any{userID}, &salaryStatus)
	f.scan(`SELECT status FROM rules.split_rules WHERE id = $1`, []any{rule}, &ruleStatus)
	if salaryStatus != "active" || ruleStatus != "paused" {
		t.Errorf("after reopening: salary %s, rule %s", salaryStatus, ruleStatus)
	}
	if got := f.balance(login.AccessToken, "/v1/salary-account"); got != salaryBefore+50_000 {
		t.Errorf("salary balance %d, want %d", got, salaryBefore+50_000)
	}
	var actions []string
	f.scan(`SELECT array_agg(action ORDER BY occurred_at, action) FROM audit.audit_logs WHERE entity_id = $1
		AND action IN ('auth.account_closed', 'auth.account_reopened')`, []any{userID}, &actions)
	if !slices.Equal(actions, []string{"auth.account_closed", "auth.account_reopened"}) {
		t.Errorf("audited %v", actions)
	}
}
