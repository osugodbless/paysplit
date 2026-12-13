package app

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// Salary, its wallet allocation and its beneficiary transfer each appear
// once in the history, however often Paystack repeats its events, and the
// transfer's row follows it to its outcome.
func TestTransactionHistory(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	tok, customer := f.verifiedUser("ngozi.history@example.com")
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
	f.payIn(customer, "T-history-1", 10_000_000, "")
	f.payIn(customer, "T-history-1", 10_000_000, "again")
	f.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'submitted'`)
	var ref string
	f.scan(`SELECT reference FROM transfers.transfers`, nil, &ref)
	for range 2 {
		f.payments.SetTransferStatus(ref, "success")
		f.must(http.StatusOK, http.MethodPost, "/v1/webhooks/paystack", "",
			map[string]any{"event": "transfer.success", "data": map[string]any{"reference": ref, "status": "success", "amount": 2_000_000}})
	}
	f.waitFor(`SELECT status = 'successful' FROM transfers.transfers`)
	f.waitFor(`SELECT count(*) = 0 FROM webhooks.events WHERE status = 'pending'`)

	list := func(token, query string) contracts.TransactionListResponse {
		t.Helper()
		var out contracts.TransactionListResponse
		if err := json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/transactions"+query, token, nil), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	all := list(tok, "")
	byType := map[contracts.TransactionType]contracts.TransactionResponse{}
	for _, x := range all.Transactions {
		byType[x.Type] = x
	}
	if len(all.Transactions) != 3 || len(byType) != 3 || all.NextBefore != nil {
		t.Fatalf("history %+v", all)
	}
	// The salary was paid before the split, so it is last.
	if last := all.Transactions[2]; last.Type != contracts.TransactionSalaryReceived || last.Reference != "T-history-1" ||
		last.Amount != 10_000_000 || last.Status != contracts.TransactionSuccessful || last.Destination != "Salary account" {
		t.Errorf("salary %+v", last)
	}
	if w := byType[contracts.TransactionWalletAllocation]; w.Amount != 3_000_000 || w.Status != contracts.TransactionSuccessful ||
		w.Destination != "Rent" || w.DestinationID == nil || w.DestinationID.String() != rent || *w.Category != "rent" {
		t.Errorf("allocation %+v", w)
	}
	if b := byType[contracts.TransactionBeneficiaryTransfer]; b.Amount != 2_000_000 || b.Status != contracts.TransactionSuccessful ||
		b.Reference != ref || b.Destination != "Mum" || b.Description != "Transfer to Mum" || *b.Category != "family" {
		t.Errorf("transfer %+v", b)
	}
	var rows int
	f.scan(`SELECT count(*) FROM reporting.transactions`, nil, &rows)
	if rows != 3 {
		t.Errorf("%d rows stored", rows)
	}

	for query, want := range map[string]int{
		"?type=beneficiary_transfer":                          1,
		"?destination_id=" + rent:                             1,
		"?status=successful&limit=2":                          2,
		"?search=t-history":                                   1,
		"?status=failed":                                      0,
		"?from=2026-12-13&to=2026-12-13&type=salary_received": 1,
	} {
		if got := list(tok, query); len(got.Transactions) != want {
			t.Errorf("%s: %d rows, want %d", query, len(got.Transactions), want)
		}
	}
	if code, _ := f.do(http.MethodGet, "/v1/transactions?type=fee", tok, nil); code != http.StatusBadRequest {
		t.Errorf("bad type: %d", code)
	}
	other, _ := f.verifiedUser("tunde.history@example.com")
	if got := list(other, ""); len(got.Transactions) != 0 {
		t.Errorf("another user sees %+v", got)
	}
}
