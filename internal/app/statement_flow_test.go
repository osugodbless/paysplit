package app

import (
	"encoding/csv"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// A statement's lines and totals reconcile with the ledger tables: each
// successful line's journal credits its amount, every journal sums to zero,
// and the totals are the dashboard's.
func TestStatementReconcilesWithTheLedger(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	tok, customer := f.verifiedUser("amaka.statement@example.com")
	rent := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/wallets", tok, map[string]string{"name": "=Rent", "category": "rent"}))
	mum := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/beneficiaries", tok, map[string]string{"name": "Mum",
		"category": "family", "bank_code": "044", "account_number": "0123456789"}))
	for _, body := range []map[string]any{
		{"name": "Mum", "destination_type": "beneficiary", "destination_id": mum, "method": "fixed", "amount": 2_000_000, "priority": 1},
		{"name": "Rent", "destination_type": "wallet", "destination_id": rent, "method": "fixed", "amount": 3_000_000, "priority": 2},
	} {
		r := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, body))
		f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+r+"/activate", tok, nil)
	}
	f.payIn(customer, "T-statement-1", 10_000_000, "")
	f.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'submitted'`)
	var ref string
	f.scan(`SELECT reference FROM transfers.transfers`, nil, &ref)
	f.payments.SetTransferStatus(ref, "success")
	f.must(http.StatusOK, http.MethodPost, "/v1/webhooks/paystack", "",
		map[string]any{"event": "transfer.success", "data": map[string]any{"reference": ref, "status": "success", "amount": 2_000_000}})
	f.waitFor(`SELECT status = 'successful' FROM reporting.transactions WHERE type = 'beneficiary_transfer'`)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/statements?from=2026-12-01&to=2026-12-31", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	recs, err := csv.NewReader(rec.Body).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	lines, totals := map[string][]string{}, map[string]int64{}
	for _, l := range recs[1:] {
		amount, _ := strconv.ParseInt(l[9], 10, 64)
		if l[3] == "total" {
			totals[l[5]] = amount
			continue
		}
		lines[l[3]] = l
		var credited int
		f.scan(`SELECT count(*) FROM ledger.entries WHERE journal_id = $1 AND amount = $2`, []any{l[14], amount}, &credited)
		var sum int64
		f.scan(`SELECT COALESCE(sum(amount), 1) FROM ledger.entries WHERE journal_id = $1`, []any{l[14]}, &sum)
		if l[4] != "successful" || credited < 1 || sum != 0 {
			t.Errorf("line %q: %d credits, journal sums to %d", l, credited, sum)
		}
	}
	if len(lines) != 3 || lines["wallet_allocation"][8] != "'=Rent" || lines["beneficiary_transfer"][12] != "Mum" {
		t.Errorf("lines %q", lines)
	}
	d := f.dashboard(tok)
	if totals["Salary received"] != 10_000_000 || totals["Salary received"] != d.SalaryReceived ||
		totals["Allocated to wallets"] != d.AllocatedToWallets || totals["Sent to beneficiaries"] != d.SentToBeneficiaries ||
		totals["Total allocated"] != 5_000_000 || totals["Transfers waiting, not counted (0)"] != 0 {
		t.Errorf("totals %v, dashboard %+v", totals, d)
	}
	var walletIn int64
	f.scan(`SELECT COALESCE(sum(e.amount), 0) FROM ledger.entries e JOIN wallet.wallets w ON w.ledger_account_id = e.account_id
		WHERE w.id = $1`, []any{rent}, &walletIn)
	if walletIn != totals["Allocated to wallets"] {
		t.Errorf("wallet ledger %d, statement %d", walletIn, totals["Allocated to wallets"])
	}
}
