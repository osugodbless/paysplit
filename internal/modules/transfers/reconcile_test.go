package transfers

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func (e *env) reconcile() contracts.ReconcileResponse {
	e.t.Helper()
	out, err := e.m.service.Reconcile(e.t.Context(), reconcileBatch)
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *env) attempts(item uuid.UUID) []Transfer {
	e.t.Helper()
	ts, err := e.m.service.store.itemTransfers(e.t.Context(), item)
	if err != nil {
		e.t.Fatal(err)
	}
	return ts
}

func (e *env) mismatches() int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(e.t.Context(), `SELECT count(*) FROM transfers.mismatches`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// The request reached the provider but its answer was lost: the transfer
// is verified, never sent again, and settled once the provider reports.
func TestTimeoutThenVerify(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.provider.LoseTransferAnswers = true
	item := e.queue(e.user(), 5_000_000)
	e.send()
	if tr := e.only(item); tr.Status != StatusUnknown || tr.NextCheckAt == nil || !tr.NextCheckAt.Equal(start.Add(unknownCheck)) {
		t.Fatalf("after the timeout %+v", tr)
	}
	if out := e.reconcile(); out.Checked != 0 {
		t.Fatalf("checked %d before it was due", out.Checked)
	}

	e.clock.Advance(unknownCheck)
	if out := e.reconcile(); out.Checked != 1 || out.Waiting != 1 {
		t.Fatalf("first check %+v", out)
	}
	tr := e.only(item)
	if tr.Status != StatusSubmitted || tr.TransferCode == nil || tr.CheckAttempts != 1 || tr.NextCheckAt == nil ||
		!tr.NextCheckAt.After(e.clock.Now()) {
		t.Fatalf("after the first check %+v", tr)
	}

	e.provider.SetTransferStatus(tr.Reference, contracts.TransferSucceeded)
	e.clock.Set(*tr.NextCheckAt)
	if out := e.reconcile(); out.Checked != 1 || out.Settled != 1 {
		t.Fatalf("second check %+v", out)
	}
	if tr := e.only(item); tr.Status != StatusSuccessful || tr.NextCheckAt != nil {
		t.Errorf("after the second check %+v", tr)
	}
	paid, _, _ := e.settled()
	if !slices.Equal(paid, []uuid.UUID{item}) {
		t.Errorf("paid %v", paid)
	}
	e.send()
	if n := len(e.provider.Transfers()); n != 1 {
		t.Errorf("the provider got %d transfers, want 1", n)
	}
	if out := e.reconcile(); out.Checked != 0 {
		t.Errorf("a settled transfer was checked again: %+v", out)
	}
}

// A request that never reached the provider is sent again under a new
// reference, but only once the provider has had time to know it.
func TestNeverReachedIsRetried(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.provider.Fail = func(op string) error {
		if op == "InitiateTransfer" {
			return errors.New("connection reset")
		}
		return nil
	}
	item := e.queue(e.user(), 5_000_000)
	e.send()

	e.clock.Advance(unknownCheck)
	if out := e.reconcile(); out.Waiting != 1 {
		t.Fatalf("not found within the grace period %+v", out)
	}
	if tr := e.only(item); tr.Status != StatusUnknown || !tr.NextCheckAt.Equal(start.Add(notFoundGrace)) {
		t.Fatalf("after the early check %+v", tr)
	}

	e.clock.Set(start.Add(notFoundGrace))
	if out := e.reconcile(); out.Retried != 1 {
		t.Fatalf("after the grace period %+v", out)
	}
	ts := e.attempts(item)
	if len(ts) != 2 || ts[0].Status != StatusFailed || *ts[0].FailureReason != contracts.PayoutNotSent ||
		ts[1].Status != StatusQueued || ts[1].Attempt != 2 || ts[1].Reference == ts[0].Reference {
		t.Fatalf("attempts %+v", ts)
	}
	if _, _, failed := e.settled(); len(failed) != 0 {
		t.Errorf("the money was released on a retry: %v", failed)
	}
	if h := e.history.Entries(); len(h) != 1 || h[0].Status != contracts.TransactionRetrying || h[0].Reference != ts[1].Reference {
		t.Errorf("history %+v", h)
	}
	again := e.reconcile()
	if again.Retried != 0 {
		t.Errorf("a second pass retried again %+v", again)
	}
	if got := e.notes.all(); len(got) != 1 || got[0].Type != contracts.NotifyTransferRetrying ||
		got[0].EventKey != item.String()+":2" || !maps.Equal(got[0].Data,
		map[string]string{"amount_kobo": "5000000", "attempt": "2", "max_attempts": "3"}) {
		t.Errorf("notices %+v", got)
	}

	e.provider.Fail = nil
	if n := e.send(); n != 0 {
		t.Errorf("sent the retry %d before its time", n)
	}
	e.clock.Advance(retryBackoff(1))
	e.send()
	sent := e.provider.Transfers()
	if ts := e.attempts(item); len(sent) != 1 || sent[0].Reference != ts[1].Reference || ts[1].Status != StatusSubmitted {
		t.Errorf("sent %+v, attempts %+v", sent, ts)
	}
}

func TestReleasedAfterMaxAttempts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.provider.Fail = func(op string) error {
		if op == "InitiateTransfer" {
			return errors.New("connection reset")
		}
		return nil
	}
	item := e.queue(e.user(), 5_000_000)
	var out contracts.ReconcileResponse
	for range maxAttempts {
		e.clock.Advance(time.Hour)
		e.send()
		e.clock.Advance(notFoundGrace)
		out = e.reconcile()
	}
	if out.Released != 1 {
		t.Fatalf("last pass %+v", out)
	}
	ts := e.attempts(item)
	if len(ts) != maxAttempts {
		t.Fatalf("%d attempts", len(ts))
	}
	for _, tr := range ts {
		if tr.Status != StatusFailed || *tr.FailureReason != contracts.PayoutNotSent {
			t.Errorf("attempt %d: %+v", tr.Attempt, tr)
		}
	}
	if _, _, got := e.settled(); !slices.Equal(got, []failed{{item, contracts.PayoutNotSent}}) {
		t.Errorf("released %v", got)
	}
	// The split marks it failed when it takes the money back.
	if h := e.history.Entries(); len(h) != 1 || h[0].Status != contracts.TransactionRetrying || h[0].Reference != ts[2].Reference {
		t.Errorf("history %+v", h)
	}
	// The last attempt isn't retried, so its notice is the failure the
	// split sends, not another retry.
	var keys []string
	for _, n := range e.notes.all() {
		keys = append(keys, n.EventKey)
	}
	if want := []string{item.String() + ":2", item.String() + ":3"}; !slices.Equal(keys, want) {
		t.Errorf("retry notices %v, want %v", keys, want)
	}
}

// A crash after the worker marked a transfer sending is caught by the
// check scheduled with it.
func TestSendingIsChecked(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	item := e.queue(e.user(), 5_000_000)
	tr := e.only(item)
	if _, err := e.pool.Exec(t.Context(), `UPDATE transfers.transfers SET status = 'sending', sent_at = $2, next_check_at = $3
		WHERE id = $1`, tr.ID, start, start.Add(sendingCheck)); err != nil {
		t.Fatal(err)
	}
	e.clock.Set(start.Add(notFoundGrace))
	if out := e.reconcile(); out.Retried != 1 {
		t.Errorf("pass %+v", out)
	}
}

type amountVerifier struct{ delta int64 }

func (a amountVerifier) VerifyTransfer(_ context.Context, ref string) (contracts.TransferResult, error) {
	return contracts.TransferResult{Reference: ref, TransferCode: "TRF_x", Status: contracts.TransferSucceeded, Amount: 5_000_000 + a.delta}, nil
}

func TestMismatchesReported(t *testing.T) {
	t.Parallel()
	t.Run("amount", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		tr := e.sent(5_000_000)
		e.m.service.verifier = amountVerifier{delta: 1}
		e.clock.Set(*tr.NextCheckAt)
		out := e.reconcile()
		if len(out.Mismatches) != 1 || out.Mismatches[0].Kind != "amount" || *out.Mismatches[0].ProviderAmount != 5_000_001 ||
			out.Mismatches[0].LocalStatus != "submitted" {
			t.Fatalf("pass %+v", out)
		}
		got := e.only(tr.ItemID)
		if got.Status != StatusSubmitted || !got.NextCheckAt.Equal(e.clock.Now().Add(time.Hour)) {
			t.Errorf("transfer %+v", got)
		}
		e.clock.Advance(time.Hour)
		if out := e.reconcile(); len(out.Mismatches) != 1 || e.mismatches() != 1 {
			t.Errorf("seen again: %+v, %d recorded", out, e.mismatches())
		}
		if paid, _, _ := e.settled(); len(paid) != 0 {
			t.Errorf("a disputed transfer was settled")
		}
	})
	t.Run("accepted then unknown to the provider", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		tr := e.sent(5_000_000)
		e.m.service.verifier = verifier{err: contracts.ErrTransferNotFound}
		e.clock.Set(start.Add(notFoundGrace))
		out := e.reconcile()
		if len(out.Mismatches) != 1 || out.Mismatches[0].ProviderStatus != "not_found" || out.Retried != 0 {
			t.Fatalf("pass %+v", out)
		}
		if got := e.attempts(tr.ItemID); len(got) != 1 || got[0].Status != StatusSubmitted {
			t.Errorf("a transfer the provider accepted was retried: %+v", got)
		}
	})
}

func TestProviderUnreachableIsCheckedLater(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tr := e.sent(5_000_000)
	e.m.service.verifier = verifier{err: errors.New("HTTP 503")}
	e.clock.Set(*tr.NextCheckAt)
	if out := e.reconcile(); out.Errors != 1 {
		t.Fatalf("pass %+v", out)
	}
	got := e.only(tr.ItemID)
	if got.Status != StatusSubmitted || got.LastError == nil || !got.NextCheckAt.After(e.clock.Now()) {
		t.Errorf("transfer %+v", got)
	}
}

// Reconcilers racing over the same due transfers check each once.
func TestConcurrentReconcilers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var items []uuid.UUID
	for range 6 {
		items = append(items, e.sent(1_000).ItemID)
	}
	for _, item := range items {
		e.provider.SetTransferStatus(e.only(item).Reference, contracts.TransferSucceeded)
	}
	e.clock.Advance(submittedCheck)
	var mu sync.Mutex
	checked := 0
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			out, err := e.m.service.Reconcile(t.Context(), reconcileBatch)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			checked += out.Checked
			mu.Unlock()
		})
	}
	wg.Wait()
	paid, _, _ := e.settled()
	if checked != len(items) || len(paid) != len(items) {
		t.Errorf("checked %d, paid %d, want %d", checked, len(paid), len(items))
	}
	calls := 0
	for _, c := range e.provider.Calls() {
		if c == "VerifyTransfer" {
			calls++
		}
	}
	if calls != len(items) {
		t.Errorf("%d verify calls, want %d", calls, len(items))
	}
}
