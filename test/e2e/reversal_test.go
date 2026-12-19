package e2e

import (
	"net/http"
	"testing"
)

// A paid transfer Paystack later reverses returns its money to the salary
// account, and the history says so.
func TestTransferReversal(t *testing.T) {
	t.Parallel()
	s := newSuite(t)
	ada := s.verified("Ada", "22200000041")
	s.rule(ada, "beneficiary", s.beneficiary(ada), "fixed", 2_000_000, 1)
	s.payIn(ada, "T-reversal-1", 10_000_000)
	ref := s.submittedTransfer()

	s.payments.SetTransferStatus(ref, "success")
	s.webhook("transfer.success", map[string]any{"reference": ref, "status": "success", "amount": 2_000_000})
	s.settled(ref)
	if got := s.balance(ada, "/v1/salary-account"); got != 8_000_000 {
		t.Fatalf("after paying: salary %d", got)
	}

	s.payments.SetTransferStatus(ref, "reversed")
	s.webhook("transfer.reversed", map[string]any{"reference": ref, "status": "reversed", "amount": 2_000_000})
	s.settled(ref)
	var status string
	var paidOut int64
	s.scan(`SELECT status FROM transfers.transfers WHERE reference = $1`, []any{ref}, &status)
	s.scan(`SELECT balance FROM ledger.accounts WHERE kind = 'external_payout' AND owner_id IS NULL`, nil, &paidOut)
	if status != "reversed" || paidOut != 0 {
		t.Errorf("transfer %s, %d still paid out", status, paidOut)
	}
	if got := s.balance(ada, "/v1/salary-account"); got != 10_000_000 {
		t.Errorf("after the reversal: salary %d", got)
	}
	var history struct {
		Transactions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"transactions"`
	}
	s.must(http.StatusOK, http.MethodGet, "/v1/transactions", ada.token, nil, &history)
	found := false
	for _, x := range history.Transactions {
		found = found || x.Type == "beneficiary_transfer" && x.Status == "reversed"
	}
	if !found {
		t.Errorf("history %+v", history.Transactions)
	}
}
