package notify

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestSendDueSends(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if err := e.m.Notifier().Notify(t.Context(), salary("income-1")); err != nil {
		t.Fatal(err)
	}
	if n, err := e.m.Worker().SendDue(t.Context()); n != 1 || err != nil {
		t.Fatalf("SendDue() = %d, %v", n, err)
	}
	out := e.outbox(t)[0]
	sent := e.mailer.Sent()
	want := contracts.Email{To: "ada@example.com", Subject: "Salary received",
		Text: "We received ₦500,000.00 in your salary account.", IdempotencyKey: out.ID.String()}
	if len(sent) != 1 || sent[0] != want {
		t.Errorf("sent %+v, want %+v", sent, want)
	}
	if out.Status != "sent" || out.SentAt == nil || !out.SentAt.Equal(start) || out.Attempts != 1 {
		t.Errorf("outbox = %+v", out)
	}
	if n, _ := e.m.Worker().SendDue(t.Context()); n != 0 {
		t.Errorf("a sent email was claimed again")
	}
}

func TestSendDueRetriesWithBackoff(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.mailer.Fail = func(contracts.Email) error { return errors.New("provider unavailable") }
	if err := e.m.Notifier().Notify(t.Context(), salary("income-1")); err != nil {
		t.Fatal(err)
	}
	wantWaits := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute,
		8 * time.Minute, 16 * time.Minute, 32 * time.Minute}
	for i, wait := range wantWaits {
		if n, _ := e.m.Worker().SendDue(t.Context()); n != 1 {
			t.Fatalf("attempt %d: claimed %d", i+1, n)
		}
		out := e.outbox(t)[0]
		now := e.clock.Now()
		if out.Status != "pending" || out.Attempts != i+1 || !out.NextAttemptAt.Equal(now.Add(wait)) ||
			out.LastError == nil || *out.LastError != "provider unavailable" {
			t.Fatalf("after attempt %d: %+v, want retry in %s", i+1, out, wait)
		}
		if n, _ := e.m.Worker().SendDue(t.Context()); n != 0 {
			t.Fatalf("attempt %d: retried before its backoff", i+1)
		}
		e.clock.Advance(wait)
	}
	if n, _ := e.m.Worker().SendDue(t.Context()); n != 1 {
		t.Fatal("last attempt not claimed")
	}
	if out := e.outbox(t)[0]; out.Status != "failed" || out.Attempts != maxAttempts {
		t.Errorf("after %d attempts: %+v, want failed", maxAttempts, out)
	}
	e.clock.Advance(maxBackoff)
	if n, _ := e.m.Worker().SendDue(t.Context()); n != 0 {
		t.Error("a failed email was claimed again")
	}
}

func TestBackoff(t *testing.T) {
	t.Parallel()
	for attempts, want := range map[int]time.Duration{
		1: 30 * time.Second, 2: time.Minute, 7: 32 * time.Minute, 8: time.Hour, 9: time.Hour, 50: time.Hour,
	} {
		if got := backoff(attempts); got != want {
			t.Errorf("backoff(%d) = %s, want %s", attempts, got, want)
		}
	}
}

func TestPermanentFailuresAreNotRetried(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.mailer.Fail = func(contracts.Email) error {
		return fmt.Errorf("address rejected: %w", contracts.ErrInvalidInput)
	}
	unknown := salary("income-2")
	unknown.UserID = uuid.MustParse("0193f0a2-7c1e-7b55-9d2a-0000000000ee") // not in the directory
	for _, n := range []contracts.Notification{salary("income-1"), unknown} {
		if err := e.m.Notifier().Notify(t.Context(), n); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := e.m.Worker().SendDue(t.Context()); n != 2 {
		t.Fatalf("claimed %d, want 2", n)
	}
	for _, out := range e.outbox(t) {
		if out.Status != "failed" || out.Attempts != 1 {
			t.Errorf("permanent failure: %+v, want failed after 1 attempt", out)
		}
	}
}

// A worker that dies mid-send leaves its row leased; another worker takes it
// only once the lease runs out.
func TestLeaseProtectsClaimedEmail(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if err := e.m.Notifier().Notify(t.Context(), salary("income-1")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.worker.store.claimDue(t.Context(), start, start.Add(lease), batchSize); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.m.Worker().SendDue(t.Context()); n != 0 {
		t.Fatal("a leased email was claimed")
	}
	e.clock.Advance(lease)
	if n, _ := e.m.Worker().SendDue(t.Context()); n != 1 || len(e.mailer.Sent()) != 1 {
		t.Fatal("email not retried after its lease")
	}
	if out := e.outbox(t)[0]; out.Status != "sent" || out.Attempts != 2 {
		t.Errorf("outbox = %+v", out)
	}
}

func TestConcurrentWorkersSendEachEmailOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	const total = 3*batchSize + 5
	for i := range total {
		if err := e.m.Notifier().Notify(t.Context(), salary(fmt.Sprint("income-", i))); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for range 4 {
		w := New(Deps{DB: e.pool, Clock: e.clock, Users: e.users, Mailer: e.mailer, Log: e.m.worker.log}).Worker()
		wg.Go(func() {
			for {
				n, err := w.SendDue(context.Background())
				if err != nil {
					t.Error(err)
				}
				if n == 0 {
					return
				}
			}
		})
	}
	wg.Wait()
	seen := map[string]int{}
	for _, m := range e.mailer.Sent() {
		seen[m.IdempotencyKey]++
	}
	if len(seen) != total || len(e.mailer.Sent()) != total {
		t.Errorf("sent %d emails for %d distinct rows, want %d each", len(e.mailer.Sent()), len(seen), total)
	}
}

func TestRunSendsUntilCancelled(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if err := e.m.Notifier().Notify(t.Context(), salary("income-1")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- e.m.Worker().Run(ctx) }()

	deadline := time.Now().Add(5 * time.Second)
	for len(e.mailer.Sent()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(e.mailer.Sent()) != 1 {
		t.Error("Run did not send the due email")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run() = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}
}
