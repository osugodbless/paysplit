package e2e

import (
	"net/http"
	"sync"
	"testing"
)

// The same salary event delivered many times at once, and again later, is
// recorded and split once.
func TestDuplicateSalaryWebhooks(t *testing.T) {
	t.Parallel()
	s := newSuite(t)
	ada := s.verified("Ada", "22200000001")
	rent := s.wallet(ada, "Rent")
	s.rule(ada, "wallet", rent, "fixed", 3_000_000, 1)
	s.payments.AddPayment(paymentFor(s, ada, "T-dup-1", 10_000_000))

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if status := s.webhook("charge.success", map[string]any{"reference": "T-dup-1", "amount": 10_000_000}); status != http.StatusOK {
				t.Errorf("delivery: %d", status)
			}
		})
	}
	wg.Wait()
	s.settled("T-dup-1")
	s.webhook("charge.success", map[string]any{"reference": "T-dup-1", "amount": 10_000_000, "redelivered": true})
	s.settled("T-dup-1")

	var incomes, runs, journals int
	s.scan(`SELECT count(*) FROM salary.incomes WHERE provider_reference = 'T-dup-1'`, nil, &incomes)
	s.scan(`SELECT count(*) FROM splits.runs`, nil, &runs)
	s.scan(`SELECT count(*) FROM ledger.journals WHERE reference LIKE '%T-dup-1%'`, nil, &journals)
	if incomes != 1 || runs != 1 || journals != 1 {
		t.Errorf("%d incomes, %d runs, %d salary journals", incomes, runs, journals)
	}
	if got := s.balance(ada, "/v1/wallets/"+rent); got != 3_000_000 {
		t.Errorf("rent %d", got)
	}
	if got := s.balance(ada, "/v1/salary-account"); got != 7_000_000 {
		t.Errorf("salary %d", got)
	}
}

// A transfer's outcome delivered twice, and a contradicting late event,
// settle it once.
func TestDuplicateTransferWebhooks(t *testing.T) {
	t.Parallel()
	s := newSuite(t)
	ada := s.verified("Ada", "22200000002")
	s.rule(ada, "beneficiary", s.beneficiary(ada), "fixed", 2_000_000, 1)
	s.payIn(ada, "T-dup-2", 10_000_000)
	ref := s.submittedTransfer()

	s.payments.SetTransferStatus(ref, "success")
	for range 3 {
		s.webhook("transfer.success", map[string]any{"reference": ref, "status": "success", "amount": 2_000_000})
	}
	s.settled(ref)
	s.webhook("transfer.failed", map[string]any{"reference": ref, "status": "failed", "amount": 2_000_000})
	s.settled(ref)

	var status string
	var payouts, paidOut int64
	s.scan(`SELECT status FROM transfers.transfers WHERE reference = $1`, []any{ref}, &status)
	s.scan(`SELECT count(*) FROM transfers.transfers`, nil, &payouts)
	s.scan(`SELECT balance FROM ledger.accounts WHERE kind = 'external_payout' AND owner_id IS NULL`, nil, &paidOut)
	if status != "successful" || payouts != 1 || paidOut != 2_000_000 {
		t.Errorf("transfer %s, %d transfers, %d paid out", status, payouts, paidOut)
	}
	if got := s.balance(ada, "/v1/salary-account"); got != 8_000_000 {
		t.Errorf("salary %d", got)
	}
}

// A webhook without Paystack's signature is refused and never stored.
func TestForgedWebhookIsRefused(t *testing.T) {
	t.Parallel()
	s := newSuite(t)
	ada := s.verified("Ada", "22200000003")
	s.payments.AddPayment(paymentFor(s, ada, "T-forged", 50_000_000))
	r := s.request(http.MethodPost, "/v1/webhooks/paystack", "", "", map[string]any{"event": "charge.success",
		"data": map[string]any{"reference": "T-forged", "amount": 50_000_000}})
	if r.status != http.StatusUnauthorized {
		t.Errorf("unsigned: %d %s", r.status, r.code)
	}
	var events, incomes int
	s.scan(`SELECT count(*) FROM webhooks.events`, nil, &events)
	s.scan(`SELECT count(*) FROM salary.incomes`, nil, &incomes)
	if events != 0 || incomes != 0 {
		t.Errorf("%d events, %d incomes", events, incomes)
	}
}
