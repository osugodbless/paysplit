package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/google/uuid"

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

// Each receipt names a journal that really moved its amount, and a
// refused payout shows why with no receipt.
func TestTransactionDetailAndReceipts(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	tok, customer := f.verifiedUser("amaka.receipts@example.com")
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
	f.payIn(customer, "T-receipt-1", 10_000_000, "")
	f.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'submitted'`)
	var ref, code string
	f.scan(`SELECT reference, transfer_code FROM transfers.transfers`, nil, &ref, &code)

	rows := func() map[contracts.TransactionType]contracts.TransactionResponse {
		t.Helper()
		var out contracts.TransactionListResponse
		if err := json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/transactions", tok, nil), &out); err != nil {
			t.Fatal(err)
		}
		m := map[contracts.TransactionType]contracts.TransactionResponse{}
		for _, x := range out.Transactions {
			m[x.Type] = x
		}
		return m
	}
	detail := func(id uuid.UUID) contracts.TransactionDetail {
		t.Helper()
		var d contracts.TransactionDetail
		if err := json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/transactions/"+id.String(), tok, nil), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	// reconciles checks the receipt against the ledger tables themselves.
	reconciles := func(id uuid.UUID, amount int64) contracts.TransactionReceipt {
		t.Helper()
		var r contracts.TransactionReceipt
		if err := json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/transactions/"+id.String()+"/receipt", tok, nil), &r); err != nil {
			t.Fatal(err)
		}
		var credited int
		f.scan(`SELECT count(*) FROM ledger.entries WHERE journal_id = $1 AND amount = $2`, []any{r.JournalID, amount}, &credited)
		var sum int64
		f.scan(`SELECT COALESCE(sum(amount), 1) FROM ledger.entries WHERE journal_id = $1`, []any{r.JournalID}, &sum)
		if r.Amount != amount || r.Status != contracts.TransactionSuccessful || credited < 1 || sum != 0 || r.Fee != 0 {
			t.Errorf("receipt %+v: %d entries credit %d, journal sums to %d", r, credited, amount, sum)
		}
		return r
	}

	m := rows()
	transfer := m[contracts.TransactionBeneficiaryTransfer]
	if d := detail(transfer.ID); d.Status != contracts.TransactionPending || d.ReceiptAvailable || d.ProviderReference == nil ||
		*d.ProviderReference != code || *d.Rule != "Mum" || d.SplitRunID == nil {
		t.Errorf("pending transfer %+v", d)
	}
	if c, _ := f.do(http.MethodGet, "/v1/transactions/"+transfer.ID.String()+"/receipt", tok, nil); c != http.StatusUnprocessableEntity {
		t.Errorf("receipt of a pending transfer: %d", c)
	}
	salary := reconciles(m[contracts.TransactionSalaryReceived].ID, 10_000_000)
	if salary.Reference != "T-receipt-1" || *salary.ProviderReference != "4099260516" || salary.Destination != "Salary account" {
		t.Errorf("salary receipt %+v", salary)
	}
	wallet := reconciles(m[contracts.TransactionWalletAllocation].ID, 3_000_000)
	if wallet.Destination != "Rent" || detail(m[contracts.TransactionWalletAllocation].ID).Rule == nil {
		t.Errorf("wallet receipt %+v", wallet)
	}

	f.payments.SetTransferStatus(ref, "success")
	f.must(http.StatusOK, http.MethodPost, "/v1/webhooks/paystack", "",
		map[string]any{"event": "transfer.success", "data": map[string]any{"reference": ref, "status": "success", "amount": 2_000_000}})
	f.waitFor(`SELECT status = 'successful' FROM reporting.transactions WHERE type = 'beneficiary_transfer'`)
	paid := reconciles(transfer.ID, 2_000_000)
	var external int
	f.scan(`SELECT count(*) FROM ledger.entries e JOIN ledger.accounts a ON a.id = e.account_id
		WHERE e.journal_id = $1 AND a.kind = 'external_payout' AND e.amount = 2000000`, []any{paid.JournalID}, &external)
	if external != 1 || paid.Destination != "Mum" || *paid.ProviderReference != code {
		t.Errorf("transfer receipt %+v, %d external payout entries", paid, external)
	}

	f.payments.SetTransferStatus(ref, "reversed")
	f.must(http.StatusOK, http.MethodPost, "/v1/webhooks/paystack", "",
		map[string]any{"event": "transfer.reversed", "data": map[string]any{"reference": ref, "status": "reversed", "amount": 2_000_000}})
	f.waitFor(`SELECT status = 'reversed' FROM reporting.transactions WHERE type = 'beneficiary_transfer'`)
	if d := detail(transfer.ID); d.ReceiptAvailable || d.FailureReason == nil ||
		*d.FailureReason != "The bank reversed it. The money is back in your salary account." {
		t.Errorf("reversed %+v", d)
	}
	if c, _ := f.do(http.MethodGet, "/v1/transactions/"+transfer.ID.String()+"/receipt", tok, nil); c != http.StatusUnprocessableEntity {
		t.Errorf("receipt of a reversed transfer: %d", c)
	}
	other, _ := f.verifiedUser("bisi.receipts@example.com")
	if c, _ := f.do(http.MethodGet, "/v1/transactions/"+transfer.ID.String(), other, nil); c != http.StatusNotFound {
		t.Errorf("another user's transaction: %d", c)
	}
}

// A transfer whose outcome is unknown is never shown as failed.
func TestUncertainTransferShowsPending(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	f.payments.Fail = func(op string) error {
		if op == "InitiateTransfer" {
			return errors.New("context deadline exceeded")
		}
		return nil
	}
	tok, customer := f.verifiedUser("chidi.uncertain@example.com")
	mum := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/beneficiaries", tok, map[string]string{"name": "Mum",
		"category": "family", "bank_code": "044", "account_number": "0123456789"}))
	r := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, map[string]any{"name": "Mum",
		"destination_type": "beneficiary", "destination_id": mum, "method": "fixed", "amount": 2_000_000, "priority": 1}))
	f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+r+"/activate", tok, nil)
	f.payIn(customer, "T-uncertain-1", 10_000_000, "")
	f.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'unknown'`)
	var out contracts.TransactionListResponse
	if err := json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/transactions?type=beneficiary_transfer", tok, nil), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Transactions) != 1 || out.Transactions[0].Status != contracts.TransactionPending {
		t.Errorf("uncertain transfer %+v", out.Transactions)
	}
}
