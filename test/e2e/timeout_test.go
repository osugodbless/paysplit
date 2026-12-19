package e2e

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/osugodbless/paysplit/test/fakes"
)

type transferRow struct {
	reference, status, reason string
	attempt                   int
}

func (s *suite) transfers() []transferRow {
	s.t.Helper()
	rows, err := s.pool.Query(s.ctx, `SELECT reference, status, COALESCE(failure_reason, ''), attempt
		FROM transfers.transfers ORDER BY attempt`)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	var out []transferRow
	for rows.Next() {
		var r transferRow
		if err := rows.Scan(&r.reference, &r.status, &r.reason, &r.attempt); err != nil {
			s.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// reconcile asks the in-flight reconciler to check now, as an admin can.
func (s *suite) reconcile() {
	s.t.Helper()
	s.must(http.StatusOK, http.MethodPost, "/v1/admin/transfers/reconcile", s.adminToken(), nil, nil)
}

// Paystack accepted the transfer but the reply was lost. Verifying finds it
// there, so it is never sent twice, and its outcome settles it once.
func TestTransferTimeoutThenVerifyFindsIt(t *testing.T) {
	t.Parallel()
	s := newSuite(t, func(p *fakes.PaymentProvider) { p.LoseTransferAnswers = true })
	ada := s.verified("Ada", "22200000011")
	s.rule(ada, "beneficiary", s.beneficiary(ada), "fixed", 2_000_000, 1)
	s.payIn(ada, "T-timeout-1", 10_000_000)
	s.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'unknown'`)

	s.clock.Advance(2 * time.Minute)
	s.reconcile()
	got := s.transfers()
	if len(got) != 1 || got[0].status != "submitted" || len(s.payments.Transfers()) != 1 {
		t.Fatalf("after verifying: %+v, %d sent", got, len(s.payments.Transfers()))
	}
	s.payments.SetTransferStatus(got[0].reference, "success")
	s.webhook("transfer.success", map[string]any{"reference": got[0].reference, "status": "success", "amount": 2_000_000})
	s.settled(got[0].reference)
	if got := s.transfers(); len(got) != 1 || got[0].status != "successful" || len(s.payments.Transfers()) != 1 {
		t.Errorf("settled: %+v, %d sent", got, len(s.payments.Transfers()))
	}
}

// The first send timed out before reaching Paystack. Verifying waits out the
// grace period, closes that attempt and sends once more under a new
// reference; there is never more than one live attempt.
func TestTransferTimeoutThenVerifyResendsOnce(t *testing.T) {
	t.Parallel()
	var dropped atomic.Bool
	s := newSuite(t, func(p *fakes.PaymentProvider) {
		p.Fail = func(op string) error {
			if op == "InitiateTransfer" && dropped.CompareAndSwap(false, true) {
				return context.DeadlineExceeded
			}
			return nil
		}
	})
	ada := s.verified("Ada", "22200000012")
	s.rule(ada, "beneficiary", s.beneficiary(ada), "fixed", 2_000_000, 1)
	s.payIn(ada, "T-timeout-2", 10_000_000)
	s.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'unknown'`)

	// Too soon to tell a lost request from a slow one.
	s.clock.Advance(2 * time.Minute)
	s.reconcile()
	if got := s.transfers(); len(got) != 1 || got[0].status != "unknown" {
		t.Fatalf("within the grace period: %+v", got)
	}

	s.clock.Advance(10 * time.Minute)
	s.reconcile()
	if got := s.transfers(); len(got) != 2 || got[1].status != "queued" {
		t.Fatalf("after the grace period: %+v", got)
	}
	// The new attempt waits a minute before it goes.
	s.clock.Advance(time.Minute)
	s.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'submitted'`)
	got := s.transfers()
	if len(got) != 2 || got[0].status != "failed" || got[0].reason != "not_sent" || got[1].attempt != 2 ||
		got[1].reference == got[0].reference || len(s.payments.Transfers()) != 1 || s.payments.Transfers()[0].Reference != got[1].reference {
		t.Fatalf("after the resend: %+v, sent %+v", got, s.payments.Transfers())
	}
	s.payments.SetTransferStatus(got[1].reference, "success")
	s.webhook("transfer.success", map[string]any{"reference": got[1].reference, "status": "success", "amount": 2_000_000})
	s.settled(got[1].reference)
	if got := s.balance(ada, "/v1/salary-account"); got != 8_000_000 {
		t.Errorf("salary %d", got)
	}
}
