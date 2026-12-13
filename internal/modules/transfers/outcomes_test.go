package transfers

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// sent queues and sends a transfer, and returns it submitted.
func (e *env) sent(amount int64) Transfer {
	e.t.Helper()
	item := e.queue(e.user(), amount)
	e.send()
	tr := e.only(item)
	if tr.Status != StatusSubmitted {
		e.t.Fatalf("transfer %s", tr.Status)
	}
	return tr
}

func (e *env) event(typ, ref string) error {
	payload, _ := json.Marshal(map[string]any{"event": typ, "data": map[string]any{"reference": ref, "status": "ignored"}})
	return e.m.OutcomeHandler().HandleWebhook(e.t.Context(), contracts.WebhookEvent{ID: uuid.Must(uuid.NewV7()),
		Provider: "paystack", Type: typ, Payload: payload})
}

func (e *env) settled() (paid, reversed []uuid.UUID, failed []failed) {
	e.outcomes.mu.Lock()
	defer e.outcomes.mu.Unlock()
	return slices.Clone(e.outcomes.paid), slices.Clone(e.outcomes.reversed), slices.Clone(e.outcomes.calls)
}

func TestOutcomeEvents(t *testing.T) {
	t.Parallel()
	// Each step sets what the provider reports, then delivers an event. The
	// event type doesn't matter: the provider's status does.
	type step struct{ provider, event string }
	tests := []struct {
		name     string
		steps    []step
		want     Status
		paid     int
		reversed int
		failed   int
		audits   []string
	}{
		{"success", []step{{"success", EventSucceeded}}, StatusSuccessful, 1, 0, 0, []string{"transfer.successful"}},
		{"failure", []step{{"failed", EventFailed}}, StatusFailed, 0, 0, 1, []string{"transfer.failed"}},
		{"reversal before success", []step{{"reversed", EventReversed}}, StatusReversed, 0, 1, 0, []string{"transfer.reversed"}},
		{"reversal after success", []step{{"success", EventSucceeded}, {"reversed", EventReversed}}, StatusReversed, 1, 1, 0,
			[]string{"transfer.successful", "transfer.reversed"}},
		{"still pending", []step{{"pending", EventSucceeded}}, StatusSubmitted, 0, 0, 0, nil},
		{"duplicate success", []step{{"success", EventSucceeded}, {"success", EventSucceeded}}, StatusSuccessful, 1, 0, 0,
			[]string{"transfer.successful"}},
		{"duplicate reversal", []step{{"reversed", EventReversed}, {"reversed", EventReversed}}, StatusReversed, 0, 1, 0,
			[]string{"transfer.reversed"}},
		// The success event is handled after the reversal: verifying shows
		// the transfer reversed, so it is never counted as paid.
		{"success event after the reversal", []step{{"reversed", EventSucceeded}, {"reversed", EventReversed}}, StatusReversed, 0, 1, 0,
			[]string{"transfer.reversed"}},
		{"failure reported after success", []step{{"success", EventSucceeded}, {"failed", EventFailed}}, StatusSuccessful, 1, 0, 0,
			[]string{"transfer.successful"}},
		{"failure then reversal", []step{{"failed", EventFailed}, {"reversed", EventReversed}}, StatusFailed, 0, 0, 1,
			[]string{"transfer.failed"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			tr := e.sent(5_000_000)
			for _, s := range tt.steps {
				e.provider.SetTransferStatus(tr.Reference, s.provider)
				if err := e.event(s.event, tr.Reference); err != nil {
					t.Fatalf("%s: %v", s.event, err)
				}
			}
			got := e.only(tr.ItemID)
			paid, reversed, failed := e.settled()
			if got.Status != tt.want || len(paid) != tt.paid || len(reversed) != tt.reversed || len(failed) != tt.failed {
				t.Errorf("transfer %s; paid %d, reversed %d, failed %d", got.Status, len(paid), len(reversed), len(failed))
			}
			if tt.want != StatusSubmitted && (got.TransferCode == nil || *got.TransferCode != "TRF_fake1") {
				t.Errorf("transfer code %v", got.TransferCode)
			}
			if tt.want == StatusFailed && (got.FailureReason == nil || *got.FailureReason != contracts.PayoutProviderFailed) {
				t.Errorf("failure reason %v", got.FailureReason)
			}
			if a := e.actions()[1:]; !slices.Equal(a, tt.audits) {
				t.Errorf("audit %v", a)
			}
			want := map[Status]contracts.TransactionStatus{StatusSuccessful: contracts.TransactionSuccessful,
				StatusFailed: contracts.TransactionFailed, StatusReversed: contracts.TransactionReversed,
				StatusSubmitted: contracts.TransactionPending}[tt.want]
			if h := e.history.Entries(); len(h) != 1 || h[0].Status != want || h[0].Reference != tr.Reference {
				t.Errorf("history %+v, want %s", h, want)
			}
		})
	}
}

// A transfer whose request timed out is settled by its outcome event.
func TestOutcomeSettlesAnUnknownTransfer(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tr := e.sent(5_000_000)
	if _, err := e.pool.Exec(t.Context(), `UPDATE transfers.transfers SET status = 'unknown', transfer_code = NULL WHERE id = $1`, tr.ID); err != nil {
		t.Fatal(err)
	}
	e.provider.SetTransferStatus(tr.Reference, "success")
	if err := e.event(EventSucceeded, tr.Reference); err != nil {
		t.Fatal(err)
	}
	if got := e.only(tr.ItemID); got.Status != StatusSuccessful || got.TransferCode == nil {
		t.Errorf("transfer %+v", got)
	}
}

type verifier struct {
	res contracts.TransferResult
	err error
}

func (v verifier) VerifyTransfer(context.Context, string) (contracts.TransferResult, error) {
	return v.res, v.err
}

func TestOutcomeEventProblems(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// verify replaces the provider's answer; nil keeps the fake's.
		verify    func(tr Transfer) *verifier
		ref       func(tr Transfer) string
		permanent bool
		ok        bool
	}{
		{"unknown reference", nil, func(Transfer) string { return "not-ours" }, false, true},
		{"no reference", nil, func(Transfer) string { return "" }, true, false},
		{"not found at the provider", func(Transfer) *verifier { return &verifier{err: contracts.ErrTransferNotFound} },
			nil, true, false},
		{"provider unavailable", func(Transfer) *verifier { return &verifier{err: errors.New("HTTP 503")} }, nil, false, false},
		{"another amount", func(tr Transfer) *verifier {
			return &verifier{res: contracts.TransferResult{Reference: tr.Reference, TransferCode: "TRF_1", Status: "success", Amount: tr.Amount + 1}}
		}, nil, true, false},
		{"another reference", func(tr Transfer) *verifier {
			return &verifier{res: contracts.TransferResult{Reference: "other", TransferCode: "TRF_1", Status: "success", Amount: tr.Amount}}
		}, nil, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			tr := e.sent(5_000_000)
			if tt.verify != nil {
				e.m.service.verifier = tt.verify(tr)
			}
			ref := tr.Reference
			if tt.ref != nil {
				ref = tt.ref(tr)
			}
			err := e.event(EventSucceeded, ref)
			if tt.ok {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || (contracts.KindOf(err) != nil) != tt.permanent {
				t.Fatalf("permanent %v: %v", tt.permanent, err)
			}
			paid, reversed, failed := e.settled()
			if got := e.only(tr.ItemID); got.Status != StatusSubmitted || len(paid)+len(reversed)+len(failed) != 0 {
				t.Errorf("transfer %s settled", got.Status)
			}
		})
	}
}

// A failing settlement leaves the transfer as it was, for the event to be
// retried.
func TestOutcomeRollsBackWhenTheSplitCantSettle(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tr := e.sent(5_000_000)
	e.provider.SetTransferStatus(tr.Reference, "success")
	e.outcomes.mu.Lock()
	e.outcomes.err = errors.New("database is down")
	e.outcomes.mu.Unlock()
	if err := e.event(EventSucceeded, tr.Reference); err == nil || contracts.KindOf(err) != nil {
		t.Fatalf("want a retryable error, got %v", err)
	}
	if got := e.only(tr.ItemID); got.Status != StatusSubmitted {
		t.Errorf("transfer %s", got.Status)
	}
}
