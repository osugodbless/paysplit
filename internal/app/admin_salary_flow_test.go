package app

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// Salary transactions on the real modules: the list finds a customer's
// receipts with their splits, and the detail keeps each rule and
// destination as they were when the split ran, after both are changed.
func TestAdminSalaryTransactions(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	admin := f.adminToken("grace.salary@paysplit.test")
	tok, customer := f.splitUser("ada.salary@example.com")
	f.splitUser("bola.salary@example.com")
	f.payIn(customer, "T-admin-salary-1", 10_000_000, "")
	f.waitFor(`SELECT count(*) = 1 FROM reporting.transactions WHERE type = 'wallet_allocation'`)
	var userID, rule, wallet string
	f.scan(`SELECT id::text FROM auth.users WHERE email = 'ada.salary@example.com'`, nil, &userID)
	f.scan(`SELECT id::text, destination_id::text FROM rules.split_rules WHERE user_id = $1`, []any{userID}, &rule, &wallet)

	// The customer renames the wallet and removes the rule afterwards.
	f.must(http.StatusOK, http.MethodPatch, "/v1/wallets/"+wallet, tok, map[string]string{"name": "Housing"})
	f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+rule+"/pause", tok, nil)
	f.must(http.StatusNoContent, http.MethodDelete, "/v1/rules/"+rule, tok, nil)

	f.must(http.StatusForbidden, http.MethodGet, "/v1/admin/salary-transactions", tok, nil)
	var list contracts.AdminSalaryTransactionList
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/admin/salary-transactions?status=split&user_id="+userID, admin, nil), &list)
	if len(list.Transactions) != 1 || list.NextBefore != nil {
		t.Fatalf("list %+v", list)
	}
	tx := list.Transactions[0]
	if tx.Customer.Email != "ada.salary@example.com" || tx.Amount != 10_000_000 || tx.Reference != "T-admin-salary-1" ||
		tx.SplitStatus != contracts.IncomeSplit || tx.Split == nil || tx.Split.ToWallets != 3_000_000 {
		t.Errorf("row %+v", tx)
	}
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/admin/salary-transactions?status=unsplit", admin, nil), &list)
	if len(list.Transactions) != 0 {
		t.Errorf("unsplit: %+v", list.Transactions)
	}

	var detail contracts.AdminSalaryTransactionDetail
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/admin/salary-transactions/"+tx.ID.String(), admin, nil), &detail)
	if detail.ProviderTransactionID == 0 || detail.Channel != "dedicated_nuban" || detail.Split == nil || len(detail.Split.Items) != 1 {
		t.Fatalf("detail %+v", detail)
	}
	item := detail.Split.Items[0]
	if item.RuleID.String() != rule || item.RuleName != "Rent" || item.DestinationName != "Rent" || item.Status != "successful" ||
		item.Actual != 3_000_000 || item.Amount == nil || *item.Amount != 3_000_000 || item.Priority != 1 {
		t.Errorf("history changed with the rule or wallet: %+v", item)
	}
}
