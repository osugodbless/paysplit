package salary

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

// closeAccount closes the user's salary account as the account closure
// does, in its own unit of work.
func (e *env) closeAccount(u uuid.UUID) {
	e.t.Helper()
	c := contracts.AccountClosure{UserID: u, ActorType: contracts.ActorUser, ActorID: u, At: e.clock.Now()}
	if err := database.NewUnitOfWork(e.pool).Do(e.t.Context(), func(ctx context.Context) error {
		return e.svc.OnAccountClosed(ctx, c)
	}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) account(u uuid.UUID) account {
	e.t.Helper()
	a, err := e.svc.store.get(e.t.Context(), u)
	if err != nil {
		e.t.Fatal(err)
	}
	return a
}

func countAction(events []contracts.AuditEvent, action string) int {
	n := 0
	for _, ev := range events {
		if ev.Action == action {
			n++
		}
	}
	return n
}

type incomeListener struct {
	mu    sync.Mutex
	heard []contracts.SalaryIncome
}

func (l *incomeListener) OnIncomeReceived(_ context.Context, in contracts.SalaryIncome) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.heard = append(l.heard, in)
}

func TestCloseSalaryAccount(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, _ := e.active()
	open := e.account(u)
	e.clock.Advance(time.Hour)
	e.closeAccount(u)

	a := e.account(u)
	at := e.clock.Now().UTC()
	if a.Status != contracts.SalaryAccountClosed || a.ClosedAt == nil || !a.ClosedAt.Equal(at) ||
		a.NextDeactivationAt == nil || !a.NextDeactivationAt.Equal(at) || a.DeactivatedAt != nil {
		t.Fatalf("closed account %+v", a)
	}
	if *a.AccountNumber != *open.AccountNumber || *a.LedgerID != *open.LedgerID || *a.ProviderID != *open.ProviderID {
		t.Error("closing dropped the account's details")
	}
	if n := countAction(e.auditor.Events(), "salary_account.closed"); n != 1 {
		t.Errorf("%d closures audited", n)
	}
	before := opens(e)
	if code, _, got := e.call(http.MethodPost, u); code != http.StatusOK || got.Status != contracts.SalaryAccountClosed ||
		got.AccountNumber == nil || *got.AccountNumber != *open.AccountNumber || got.NextStep != nil {
		t.Errorf("open after closing: %d %+v", code, got)
	}
	if opens(e) != before {
		t.Error("a closed account was opened again")
	}
	e.closeAccount(u)
	if n := countAction(e.auditor.Events(), "salary_account.closed"); n != 1 {
		t.Errorf("closing twice audited %d closures", n)
	}

	// A user who never opened one has nothing to close; one whose attempt
	// failed closes without anything to deactivate.
	never := e.user(true, false)
	e.closeAccount(never)
	if got := e.account(never).Status; got != contracts.SalaryAccountNotStarted {
		t.Errorf("never opened: %s", got)
	}
	failed := e.user(true, false)
	e.provider.Fail = func(op string) error {
		if op == "OpenDedicatedAccount" {
			return errors.New("provider down")
		}
		return nil
	}
	e.call(http.MethodPost, failed)
	e.provider.Fail = nil
	e.closeAccount(failed)
	if a := e.account(failed); a.Status != contracts.SalaryAccountClosed || a.NextDeactivationAt != nil {
		t.Errorf("failed then closed: %+v", a)
	}
}

// Money that still reaches a closed account is recorded but not split,
// and the closure check reports it.
func TestPayinAfterClosure(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	listener := &incomeListener{}
	e.svc.incomeListeners = append(e.svc.incomeListeners, listener)
	u, code := e.active()
	e.closeAccount(u)
	e.provider.AddPayment(payment("T-after-close", code, 250000))
	if err := e.svc.HandleWebhook(t.Context(), event("T-after-close")); err != nil {
		t.Fatal(err)
	}
	if got := e.incomes(); len(got) != 1 || got[0].userID != u || got[0].amount != 250000 || got[0].status != "unsplit" {
		t.Fatalf("incomes %+v", got)
	}
	if len(listener.heard) != 0 {
		t.Error("an income on a closed account was sent to be split")
	}
	var meta map[string]string
	for _, ev := range e.auditor.Events() {
		if ev.Action == "salary.received" {
			meta = ev.Metadata
		}
	}
	if meta["account_closed"] != "true" {
		t.Errorf("audit metadata %v", meta)
	}
	if _, _, got := e.call(http.MethodGet, u); got.Status != contracts.SalaryAccountClosed || got.Balance != 250000 {
		t.Errorf("closed account view %+v", got)
	}
	blockers, err := e.svc.ClosureBlockers(t.Context(), u)
	if err != nil || !slices.Equal(blockers, []contracts.ClosureBlocker{{Code: contracts.BlockerSalaryUnsplit,
		Message: "1 salary payment hasn't been split yet."}}) {
		t.Errorf("blockers %+v, %v", blockers, err)
	}

	// An open account still announces its incomes.
	other, otherCode := e.active()
	e.provider.AddPayment(payment("T-open", otherCode, 100))
	if err := e.svc.HandleWebhook(t.Context(), event("T-open")); err != nil {
		t.Fatal(err)
	}
	if len(listener.heard) != 1 || listener.heard[0].UserID != other {
		t.Errorf("heard %+v", listener.heard)
	}
}

func TestSalaryClosureBlockers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, code := e.active()
	check := func(want []contracts.ClosureBlocker) {
		t.Helper()
		got, err := e.svc.ClosureBlockers(t.Context(), u)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("blockers %+v, %v; want %+v", got, err, want)
		}
	}
	check(nil)
	for _, ref := range []string{"T-1", "T-2"} {
		e.provider.AddPayment(payment(ref, code, 100))
		if err := e.svc.HandleWebhook(t.Context(), event(ref)); err != nil {
			t.Fatal(err)
		}
	}
	check([]contracts.ClosureBlocker{{Code: contracts.BlockerSalaryUnsplit, Message: "2 salary payments haven't been split yet."}})
	if _, err := e.pool.Exec(t.Context(), `UPDATE salary.incomes SET split_status = 'split' WHERE user_id = $1`, u); err != nil {
		t.Fatal(err)
	}
	check(nil)
}

func TestDeactivateClosedAccounts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, _ := e.active()
	providerID := *e.account(u).ProviderID
	if n, err := e.svc.Deactivate(t.Context(), 10); err != nil || n != 0 {
		t.Fatalf("nothing closed: %d, %v", n, err)
	}
	e.closeAccount(u)

	// A provider error is retried after a wait that grows.
	e.provider.Fail = func(op string) error {
		if op == "DeactivateDedicatedAccount" {
			return errors.New("provider down")
		}
		return nil
	}
	for attempt, wait := range []time.Duration{time.Minute, 2 * time.Minute} {
		if n, err := e.svc.Deactivate(t.Context(), 10); err != nil || n != 0 {
			t.Fatalf("attempt %d: %d, %v", attempt+1, n, err)
		}
		a := e.account(u)
		if a.DeactivationAttempts != attempt+1 || !a.NextDeactivationAt.Equal(e.clock.Now().UTC().Add(wait)) || a.DeactivatedAt != nil {
			t.Fatalf("attempt %d: %+v", attempt+1, a)
		}
		if n, _ := e.svc.Deactivate(t.Context(), 10); n != 0 {
			t.Fatal("retried before the wait")
		}
		e.clock.Advance(wait)
	}
	e.provider.Fail = nil
	if n, err := e.svc.Deactivate(t.Context(), 10); err != nil || n != 1 {
		t.Fatalf("deactivate: %d, %v", n, err)
	}
	a := e.account(u)
	if a.DeactivatedAt == nil || a.NextDeactivationAt != nil || a.DeactivationAttempts != 3 || a.Status != contracts.SalaryAccountClosed {
		t.Errorf("deactivated account %+v", a)
	}
	if got := e.provider.Deactivated(); !slices.Equal(got, []int64{providerID}) {
		t.Errorf("provider deactivated %v", got)
	}
	if countAction(e.auditor.Events(), "salary_account.deactivated") != 1 {
		t.Error("deactivation not audited")
	}
	e.clock.Advance(time.Hour)
	if n, _ := e.svc.Deactivate(t.Context(), 10); n != 0 || len(e.provider.Deactivated()) != 1 {
		t.Error("deactivated twice")
	}
}

// A refusal is kept for a person to look at and never retried.
func TestDeactivationRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, _ := e.active()
	e.closeAccount(u)
	e.provider.Fail = func(op string) error {
		if op == "DeactivateDedicatedAccount" {
			return contracts.ErrInvalidInput
		}
		return nil
	}
	if n, err := e.svc.Deactivate(t.Context(), 10); err != nil || n != 0 {
		t.Fatalf("%d, %v", n, err)
	}
	a := e.account(u)
	if a.DeactivationError != deactivationRefused || a.NextDeactivationAt != nil || a.DeactivatedAt != nil {
		t.Errorf("refused %+v", a)
	}
	if countAction(e.auditor.Events(), "salary_account.deactivation_refused") != 1 {
		t.Error("refusal not audited")
	}
	e.provider.Fail = nil
	e.clock.Advance(24 * time.Hour)
	if n, _ := e.svc.Deactivate(t.Context(), 10); n != 0 {
		t.Error("a refusal was retried")
	}
}

// An account that closes while the provider is opening it stays closed;
// the account the provider opened is recorded and deactivated.
func TestAccountClosedWhileOpening(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(true, false)
	e.provider.hold(t)
	done := make(chan contracts.SalaryAccountResponse)
	go func() {
		_, _, got := e.call(http.MethodPost, u)
		done <- got
	}()
	if !waitFor(5*time.Second, func() bool { return e.provider.waiting.Load() == 1 }) {
		t.Fatal("the open never reached the provider")
	}
	e.closeAccount(u)
	e.provider.release()
	if got := <-done; got.Status != contracts.SalaryAccountClosed {
		t.Errorf("open answered %+v", got)
	}
	a := e.account(u)
	if a.Status != contracts.SalaryAccountClosed || a.ProviderID == nil || a.LedgerID != nil || a.NextDeactivationAt == nil {
		t.Fatalf("account %+v", a)
	}
	if e.ledger.count() != 0 {
		t.Error("a ledger account was opened for a closed account")
	}
	if n, err := e.svc.Deactivate(t.Context(), 10); err != nil || n != 1 {
		t.Fatalf("deactivate: %d, %v", n, err)
	}
	if got := e.provider.Deactivated(); !slices.Equal(got, []int64{*a.ProviderID}) {
		t.Errorf("provider deactivated %v", got)
	}
}

func TestDeactivationWait(t *testing.T) {
	t.Parallel()
	for attempts, want := range map[int]time.Duration{
		0: time.Minute, 1: time.Minute, 2: 2 * time.Minute, 3: 4 * time.Minute, 6: 32 * time.Minute, 7: time.Hour, 50: time.Hour,
	} {
		if got := deactivationWait(attempts); got != want {
			t.Errorf("%d attempts: %v, want %v", attempts, got, want)
		}
	}
}

func (e *env) reopenAccount(u uuid.UUID) {
	e.t.Helper()
	c := contracts.AccountClosure{UserID: u, ActorType: contracts.ActorAdmin, ActorID: uuid.Must(uuid.NewV7()), At: e.clock.Now(), Reason: "reopen"}
	if err := database.NewUnitOfWork(e.pool).Do(e.t.Context(), func(ctx context.Context) error {
		return e.svc.OnAccountReopened(ctx, c)
	}); err != nil {
		e.t.Fatal(err)
	}
}

// Reopened before the provider deactivated it, the account comes back as it
// was, and takes and splits salary again.
func TestReopenBeforeDeactivation(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	listener := &incomeListener{}
	e.svc.incomeListeners = append(e.svc.incomeListeners, listener)
	u, code := e.active()
	before := e.account(u)
	e.closeAccount(u)
	e.reopenAccount(u)
	a := e.account(u)
	if a.Status != contracts.SalaryAccountActive || a.ClosedAt != nil || a.NextDeactivationAt != nil ||
		*a.AccountNumber != *before.AccountNumber || *a.LedgerID != *before.LedgerID {
		t.Fatalf("reopened %+v", a)
	}
	if countAction(e.auditor.Events(), "salary_account.reopened") != 1 {
		t.Error("reopening not audited")
	}
	if n, _ := e.svc.Deactivate(t.Context(), 10); n != 0 || len(e.provider.Deactivated()) != 0 {
		t.Error("a reopened account was deactivated")
	}
	e.provider.AddPayment(payment("T-reopened", code, 100))
	if err := e.svc.HandleWebhook(t.Context(), event("T-reopened")); err != nil {
		t.Fatal(err)
	}
	if len(listener.heard) != 1 {
		t.Error("salary on a reopened account wasn't sent to be split")
	}
	// Reopening an open account changes nothing.
	e.reopenAccount(u)
	if countAction(e.auditor.Events(), "salary_account.reopened") != 1 {
		t.Error("an open account was reopened")
	}
}

// Reopened after the provider deactivated it, the account opens again with
// a new number and the same ledger account, so the money in it is kept.
func TestReopenAfterDeactivation(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, code := e.active()
	e.provider.AddPayment(payment("T-frozen", code, 700_000))
	if err := e.svc.HandleWebhook(t.Context(), event("T-frozen")); err != nil {
		t.Fatal(err)
	}
	before := e.account(u)
	e.closeAccount(u)
	if n, err := e.svc.Deactivate(t.Context(), 10); err != nil || n != 1 {
		t.Fatalf("deactivate: %d, %v", n, err)
	}
	e.reopenAccount(u)
	code1, _, got := e.call(http.MethodGet, u)
	if code1 != http.StatusOK || got.Status != contracts.SalaryAccountFailed || step(got) != "retry" || got.Reason != reasonReopened {
		t.Fatalf("after reopening: %d %+v", code1, got)
	}
	if a := e.account(u); a.ClosedAt != nil || a.DeactivatedAt != nil || a.DeactivationAttempts != 0 {
		t.Errorf("closure details kept: %+v", a)
	}
	ledgers := e.ledger.count()
	if _, _, got = e.call(http.MethodPost, u); got.Status != contracts.SalaryAccountActive || got.Balance != 700_000 ||
		*got.AccountNumber == *before.AccountNumber {
		t.Fatalf("opened again: %+v", got)
	}
	if a := e.account(u); *a.LedgerID != *before.LedgerID || e.ledger.count() != ledgers {
		t.Error("opening again made a new ledger account")
	}
}

// A reopen that lands while the provider is deactivating the account
// leaves it to be opened again, not active on a dead account.
func TestReopenWhileDeactivating(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, _ := e.active()
	e.closeAccount(u)
	e.provider.Fail = func(op string) error {
		if op == "DeactivateDedicatedAccount" {
			e.reopenAccount(u)
		}
		return nil
	}
	if n, err := e.svc.Deactivate(t.Context(), 10); err != nil || n != 1 {
		t.Fatalf("deactivate: %d, %v", n, err)
	}
	a := e.account(u)
	if a.Status != contracts.SalaryAccountFailed || a.Reason != reasonReopened {
		t.Errorf("account %+v", a)
	}
}
