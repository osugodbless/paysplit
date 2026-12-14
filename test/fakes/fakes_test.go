package fakes_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/test/fakes"
)

func TestClock(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 1, 25, 9, 0, 0, 0, time.UTC)
	c := fakes.NewClock(start)

	if got := c.Now(); !got.Equal(start) {
		t.Fatalf("Now() = %v, want %v", got, start)
	}
	if got := c.Now(); !got.Equal(start) {
		t.Fatalf("clock moved on its own: %v", got)
	}

	c.Advance(90 * time.Minute)
	if want := start.Add(90 * time.Minute); !c.Now().Equal(want) {
		t.Errorf("after Advance: %v, want %v", c.Now(), want)
	}

	c.Advance(-30 * time.Minute)
	if want := start.Add(60 * time.Minute); !c.Now().Equal(want) {
		t.Errorf("after negative Advance: %v, want %v", c.Now(), want)
	}

	earlier := start.Add(-24 * time.Hour)
	c.Set(earlier)
	if !c.Now().Equal(earlier) {
		t.Errorf("after Set: %v, want %v", c.Now(), earlier)
	}
}

func TestClockConcurrentAdvance(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := fakes.NewClock(start)
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			c.Advance(time.Second)
			_ = c.Now()
		})
	}
	wg.Wait()
	if want := start.Add(100 * time.Second); !c.Now().Equal(want) {
		t.Errorf("Now() = %v, want %v", c.Now(), want)
	}

	// Set racing with readers must be safe too.
	for range 50 {
		wg.Go(func() { c.Set(start) })
		wg.Go(func() { _ = c.Now() })
	}
	wg.Wait()
	if want := start; !c.Now().Equal(want) {
		t.Errorf("Now() = %v, want %v", c.Now(), want)
	}
}

func TestSequentialIDs(t *testing.T) {
	t.Parallel()
	gen := fakes.SequentialIDs()
	want := []string{
		"00000000-0000-0000-0000-000000000001",
		"00000000-0000-0000-0000-000000000002",
		"00000000-0000-0000-0000-000000000003",
	}
	for i, w := range want {
		id, err := gen()
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		if id.String() != w {
			t.Errorf("call %d = %s, want %s", i, id, w)
		}
	}

	// A new generator starts its own sequence.
	id, _ := fakes.SequentialIDs()()
	if id.String() != want[0] {
		t.Errorf("fresh generator = %s, want %s", id, want[0])
	}
}

func TestSequentialIDsPastOneByte(t *testing.T) {
	t.Parallel()
	gen := fakes.SequentialIDs()
	var id uuid.UUID
	for range 257 {
		id, _ = gen()
	}
	if want := "00000000-0000-0000-0000-000000000101"; id.String() != want {
		t.Errorf("257th id = %s, want %s", id, want)
	}
}

func TestSequentialIDsUniqueUnderConcurrency(t *testing.T) {
	t.Parallel()
	gen := fakes.SequentialIDs()
	const n = 1000
	ids := make(chan uuid.UUID, n)
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			id, err := gen()
			if err != nil {
				t.Error(err)
			}
			ids <- id
		})
	}
	wg.Wait()
	close(ids)
	seen := map[uuid.UUID]bool{}
	for id := range ids {
		if seen[id] {
			t.Fatalf("duplicate id %s", id)
		}
		seen[id] = true
	}
	if len(seen) != n {
		t.Errorf("got %d ids, want %d", len(seen), n)
	}
}

func TestFailingIDs(t *testing.T) {
	t.Parallel()
	boom := errors.New("entropy exhausted")
	id, err := fakes.FailingIDs(boom)()
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want %v", err, boom)
	}
	if id != uuid.Nil {
		t.Errorf("id = %s, want nil uuid", id)
	}
}

func TestUnitOfWork(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	wrappedBoom := fmt.Errorf("op: %w", boom)
	commitFailed := errors.New("commit failed")

	tests := []struct {
		name          string
		commitErr     error
		fn            func(ctx context.Context, u *fakes.UnitOfWork) error
		wantErr       error
		wantCommits   int
		wantRollbacks int
	}{
		{
			name:        "success commits",
			fn:          func(context.Context, *fakes.UnitOfWork) error { return nil },
			wantCommits: 1,
		},
		{
			name:          "error rolls back and comes back unchanged",
			fn:            func(context.Context, *fakes.UnitOfWork) error { return wrappedBoom },
			wantErr:       wrappedBoom,
			wantRollbacks: 1,
		},
		{
			name:          "commit error rolls back",
			commitErr:     commitFailed,
			fn:            func(context.Context, *fakes.UnitOfWork) error { return nil },
			wantErr:       commitFailed,
			wantRollbacks: 1,
		},
		{
			name: "nested success joins the outer transaction",
			fn: func(ctx context.Context, u *fakes.UnitOfWork) error {
				return u.Do(ctx, func(context.Context) error { return nil })
			},
			wantCommits: 1,
		},
		{
			name: "nested error rolls back the outer transaction",
			fn: func(ctx context.Context, u *fakes.UnitOfWork) error {
				return u.Do(ctx, func(context.Context) error { return boom })
			},
			wantErr:       boom,
			wantRollbacks: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u := &fakes.UnitOfWork{CommitErr: tc.commitErr}
			err := u.Do(context.Background(), func(ctx context.Context) error {
				if !fakes.InTx(ctx) {
					t.Error("fn context is not marked as in a transaction")
				}
				return tc.fn(ctx, u)
			})
			if tc.wantErr == nil && err != nil {
				t.Fatalf("Do() = %v, want nil", err)
			}
			// The contract says "unchanged": the exact value, not a rewrap.
			if tc.wantErr != nil && err != tc.wantErr {
				t.Fatalf("Do() = %#v, want exactly %#v", err, tc.wantErr)
			}
			if got := u.Begun(); got != 1 {
				t.Errorf("Begun() = %d, want 1", got)
			}
			if got := u.Commits(); got != tc.wantCommits {
				t.Errorf("Commits() = %d, want %d", got, tc.wantCommits)
			}
			if got := u.Rollbacks(); got != tc.wantRollbacks {
				t.Errorf("Rollbacks() = %d, want %d", got, tc.wantRollbacks)
			}
		})
	}
}

func TestUnitOfWorkPanicRollsBackAndRepanics(t *testing.T) {
	t.Parallel()
	u := &fakes.UnitOfWork{}
	func() {
		defer func() {
			if r := recover(); r != "kaboom" {
				t.Errorf("recover() = %v, want kaboom", r)
			}
		}()
		_ = u.Do(context.Background(), func(context.Context) error { panic("kaboom") })
	}()
	if u.Commits() != 0 || u.Rollbacks() != 1 {
		t.Errorf("commits=%d rollbacks=%d, want 0 and 1", u.Commits(), u.Rollbacks())
	}
}

func TestUnitOfWorkDoneContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	u := &fakes.UnitOfWork{}
	ran := false
	err := u.Do(ctx, func(context.Context) error { ran = true; return nil })
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Do() = %v, want context.Canceled", err)
	}
	if ran {
		t.Error("fn ran on a cancelled context")
	}
	if u.Begun() != 0 || u.Commits() != 0 || u.Rollbacks() != 0 {
		t.Errorf("begun=%d commits=%d rollbacks=%d, want all 0", u.Begun(), u.Commits(), u.Rollbacks())
	}
}

func TestInTxOutsideUnitOfWork(t *testing.T) {
	t.Parallel()
	if fakes.InTx(context.Background()) {
		t.Error("InTx(background) = true")
	}
}

func TestUnitOfWorkConcurrent(t *testing.T) {
	t.Parallel()
	u := &fakes.UnitOfWork{}
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			_ = u.Do(context.Background(), func(context.Context) error {
				if i%2 == 0 {
					return errors.New("odd one out")
				}
				return nil
			})
			// Readers race with writers on purpose.
			_, _, _ = u.Begun(), u.Commits(), u.Rollbacks()
		})
	}
	wg.Wait()
	if u.Begun() != 50 || u.Commits() != 25 || u.Rollbacks() != 25 {
		t.Errorf("begun=%d commits=%d rollbacks=%d, want 50/25/25", u.Begun(), u.Commits(), u.Rollbacks())
	}
}

func TestAuditor(t *testing.T) {
	t.Parallel()
	a := &fakes.Auditor{}
	md := map[string]string{"k": "v"}
	ev := contracts.AuditEvent{ActorType: contracts.ActorSystem, Action: "jobs.ran", Metadata: md}

	if err := a.Record(t.Context(), ev); err != nil {
		t.Fatal(err)
	}
	md["k"] = "changed after recording"
	got := a.Events()
	if len(got) != 1 || got[0].Action != "jobs.ran" || got[0].Metadata["k"] != "v" {
		t.Errorf("Events() = %+v, want the event as recorded", got)
	}
	got[0].Action = "tampered"
	got[0].Metadata["k"] = "tampered"
	if again := a.Events()[0]; again.Action != "jobs.ran" || again.Metadata["k"] != "v" {
		t.Errorf("Events() shares the fake's storage: %+v", again)
	}

	invalid := contracts.AuditEvent{ActorType: contracts.ActorUser, Action: "wallet.created"} // no actor id
	if err := a.Record(t.Context(), invalid); !errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("Record(invalid) = %v, want ErrInvalidInput", err)
	}

	boom := errors.New("db down")
	a.Err = boom
	if err := a.Record(t.Context(), ev); !errors.Is(err, boom) {
		t.Errorf("Record() = %v, want %v", err, boom)
	}
	if n := len(a.Events()); n != 1 {
		t.Errorf("a failed Record was kept: %d events", n)
	}
}

func TestAuditorConcurrent(t *testing.T) {
	t.Parallel()
	a := &fakes.Auditor{}
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			_ = a.Record(context.Background(), contracts.AuditEvent{ActorType: contracts.ActorSystem, Action: "jobs.ran"})
		})
	}
	wg.Wait()
	if n := len(a.Events()); n != 50 {
		t.Errorf("events = %d, want 50", n)
	}
}

func TestMailer(t *testing.T) {
	t.Parallel()
	boom := errors.New("smtp down")
	m := &fakes.Mailer{Fail: func(e contracts.Email) error {
		if e.To == "bad@example.com" {
			return boom
		}
		return nil
	}}
	if err := m.Send(t.Context(), contracts.Email{To: "ok@example.com", Subject: "s"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Send(t.Context(), contracts.Email{To: "bad@example.com"}); !errors.Is(err, boom) {
		t.Errorf("Send() = %v, want %v", err, boom)
	}
	sent := m.Sent()
	if len(sent) != 1 || sent[0].To != "ok@example.com" {
		t.Errorf("Sent() = %+v", sent)
	}
	sent[0].To = "tampered"
	if m.Sent()[0].To != "ok@example.com" {
		t.Error("Sent() shares storage")
	}
}

func TestUsers(t *testing.T) {
	t.Parallel()
	u := &fakes.Users{}
	id := uuid.New()
	if _, err := u.ContactEmail(t.Context(), id); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("unknown user: err = %v, want ErrNotFound", err)
	}
	u.Add(id, "ada@example.com")
	if got, err := u.ContactEmail(t.Context(), id); err != nil || got != "ada@example.com" {
		t.Errorf("ContactEmail() = %q, %v", got, err)
	}
}

func TestNotifier(t *testing.T) {
	t.Parallel()
	n := &fakes.Notifier{}
	user := uuid.Must(uuid.NewV7())
	data := map[string]string{"k": "v"}
	note := contracts.Notification{UserID: user, Type: contracts.NotifyWelcome, EventKey: "signup", Data: data}

	for range 2 {
		if err := n.Notify(t.Context(), note); err != nil {
			t.Fatal(err)
		}
	}
	data["k"] = "changed"
	got := n.Sent()
	if len(got) != 1 || got[0].Data["k"] != "v" {
		t.Fatalf("Sent() = %+v, want one notice as sent", got)
	}
	got[0].Data["k"] = "tampered"
	if n.Sent()[0].Data["k"] != "v" {
		t.Error("Sent() shares the fake's storage")
	}

	other := note
	other.EventKey = "another"
	if err := n.Notify(t.Context(), other); err != nil || len(n.Sent()) != 2 {
		t.Errorf("a different event key was dropped: %v", err)
	}

	boom := errors.New("db down")
	n.Err = boom
	if err := n.Notify(t.Context(), contracts.Notification{UserID: user, Type: contracts.NotifySecurityAlert, EventKey: "x"}); !errors.Is(err, boom) {
		t.Errorf("Notify() = %v, want %v", err, boom)
	}
	if len(n.Sent()) != 2 {
		t.Error("a failed Notify was kept")
	}
}

func TestPaymentProvider(t *testing.T) {
	t.Parallel()
	p := fakes.NewPaymentProvider()
	ctx := t.Context()
	if banks, err := p.ListBanks(ctx); err != nil || len(banks) != 2 {
		t.Errorf("banks: %v %v", banks, err)
	}
	if got, err := p.ResolveAccount(ctx, "0123456789", "044"); err != nil || got.AccountName != "ADA LOVELACE" {
		t.Errorf("resolve: %+v %v", got, err)
	}
	if _, err := p.ResolveAccount(ctx, "0123456789", "058"); !errors.Is(err, contracts.ErrAccountNotResolved) {
		t.Errorf("unknown account: %v", err)
	}
	in := contracts.RecipientInput{Name: "ADA LOVELACE", AccountNumber: "0123456789", BankCode: "044"}
	a, err := p.CreateRecipient(ctx, in)
	b, _ := p.CreateRecipient(ctx, in)
	if err != nil || a != b || a.BankName != "Access Bank" || a.Code == "" {
		t.Errorf("recipients: %+v %+v %v", a, b, err)
	}
	boom := errors.New("boom")
	p.Fail = func(op string) error {
		if op == "ListBanks" {
			return boom
		}
		return nil
	}
	if _, err := p.ListBanks(ctx); !errors.Is(err, boom) {
		t.Errorf("fail: %v", err)
	}
	if calls := p.Calls(); len(calls) != 6 || calls[5] != "ListBanks" {
		t.Errorf("calls: %v", calls)
	}
}

func TestChargeTestPayin(t *testing.T) {
	t.Parallel()
	p := fakes.NewPaymentProvider()
	a, err := p.OpenDedicatedAccount(t.Context(), contracts.DedicatedAccountInput{Email: "ada@example.com", FirstName: "Ada", LastName: "L", Phone: "+2348012345678"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.ChargeTestPayin(t.Context(), contracts.TestPayinInput{Email: "ada@example.com", Amount: 500, Reference: "r1"})
	if err != nil || got.Status != contracts.TransactionSucceeded {
		t.Fatalf("%+v %v", got, err)
	}
	tx, err := p.VerifyTransaction(t.Context(), "r1")
	if err != nil || tx.CustomerCode != a.CustomerCode || tx.Amount != 500 || tx.Status != contracts.TransactionSucceeded {
		t.Errorf("verify: %+v %v", tx, err)
	}
	p.ChargeStatus = "failed"
	if got, _ := p.ChargeTestPayin(t.Context(), contracts.TestPayinInput{Email: "ada@example.com", Amount: 500, Reference: "r2"}); got.Status != "failed" {
		t.Errorf("status %q", got.Status)
	}
	if _, err := p.VerifyTransaction(t.Context(), "r2"); !errors.Is(err, contracts.ErrPaymentNotFound) {
		t.Errorf("a declined charge was recorded: %v", err)
	}
}

func TestHistory(t *testing.T) {
	t.Parallel()
	h := &fakes.History{}
	id := uuid.New()
	e := contracts.HistoryEntry{Source: contracts.SourceSplitItem, SourceID: id, Status: contracts.TransactionPending, Reference: "a"}
	for range 2 {
		if err := h.Record(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []contracts.TransactionStatus{contracts.TransactionRetrying, contracts.TransactionSuccessful,
		contracts.TransactionFailed, contracts.TransactionReversed, contracts.TransactionPending} {
		if err := h.Progress(t.Context(), contracts.HistoryUpdate{Source: e.Source, SourceID: id, Status: s, Reference: "b"}); err != nil {
			t.Fatal(err)
		}
	}
	if got := h.Entries(); len(got) != 1 || got[0].Status != contracts.TransactionReversed || got[0].Reference != "b" {
		t.Errorf("entries %+v", got)
	}
}

// A deactivated account is replaced by a new one for the same customer, as
// Paystack does.
func TestPaymentProviderReopensDedicatedAccounts(t *testing.T) {
	t.Parallel()
	p := fakes.NewPaymentProvider()
	in := contracts.DedicatedAccountInput{Email: "ada@example.com", FirstName: "Ada", LastName: "Lovelace", Phone: "+2348031234567"}
	first, err := p.OpenDedicatedAccount(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := p.OpenDedicatedAccount(t.Context(), in); again != first {
		t.Errorf("a repeat opened %+v, want %+v", again, first)
	}
	if err := p.DeactivateDedicatedAccount(t.Context(), first.ProviderID); err != nil {
		t.Fatal(err)
	}
	if err := p.DeactivateDedicatedAccount(t.Context(), first.ProviderID); !errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("deactivating twice: %v", err)
	}
	next, err := p.OpenDedicatedAccount(t.Context(), in)
	if err != nil || next.ProviderID == first.ProviderID || next.AccountNumber == first.AccountNumber ||
		next.CustomerCode != first.CustomerCode {
		t.Errorf("reopened %+v after %+v, %v", next, first, err)
	}
	if got := p.Deactivated(); len(got) != 1 || got[0] != first.ProviderID {
		t.Errorf("deactivated %v", got)
	}
}
