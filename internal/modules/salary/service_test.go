package salary

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/migrations"
	"github.com/osugodbless/paysplit/test/fakes"
)

var start = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

type fakeLedger struct {
	contracts.Ledger
	mu       sync.Mutex
	accounts map[uuid.UUID]contracts.LedgerAccount
	journals map[string]contracts.Journal
	failPost error
}

func (l *fakeLedger) SystemAccount(_ context.Context, kind string) (contracts.LedgerAccount, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, a := range l.accounts {
		if a.OwnerID == nil && a.Kind == kind {
			return a, nil
		}
	}
	a := contracts.LedgerAccount{ID: uuid.Must(uuid.NewV7()), Kind: kind, Currency: "NGN", AllowNegative: true}
	l.accounts[a.ID] = a
	return a, nil
}

// Post applies a journal once per reference; it can't take part in the
// transaction, so a rolled-back caller leaves its journal behind.
func (l *fakeLedger) Post(_ context.Context, in contracts.PostJournal) (contracts.Journal, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failPost != nil {
		return contracts.Journal{}, l.failPost
	}
	if j, ok := l.journals[in.Reference]; ok {
		return j, nil
	}
	var sum int64
	j := contracts.Journal{ID: uuid.Must(uuid.NewV7()), Reference: in.Reference, Kind: in.Kind, Description: in.Description, Metadata: in.Metadata}
	for _, e := range in.Entries {
		sum += e.Amount
		a := l.accounts[e.AccountID]
		a.Balance += e.Amount
		l.accounts[e.AccountID] = a
		j.Entries = append(j.Entries, contracts.LedgerEntry{AccountID: e.AccountID, Amount: e.Amount, Balance: a.Balance})
	}
	if sum != 0 {
		return contracts.Journal{}, errors.New("journal does not sum to zero")
	}
	l.journals[in.Reference] = j
	return j, nil
}

func (l *fakeLedger) OpenAccount(_ context.Context, in contracts.OpenAccountInput) (contracts.LedgerAccount, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	owner := in.OwnerID
	a := contracts.LedgerAccount{ID: uuid.Must(uuid.NewV7()), OwnerID: &owner, Kind: in.Kind, Name: in.Name, Currency: "NGN"}
	l.accounts[a.ID] = a
	return a, nil
}

func (l *fakeLedger) Account(_ context.Context, id uuid.UUID) (contracts.LedgerAccount, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	a, ok := l.accounts[id]
	if !ok {
		return a, contracts.ErrLedgerAccountNotFound
	}
	return a, nil
}

func (l *fakeLedger) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.accounts)
}

type eligibility struct {
	mu       sync.Mutex
	approved map[uuid.UUID]bool
}

func (e *eligibility) Eligibility(_ context.Context, u uuid.UUID) (contracts.EligibilityStatus, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return contracts.EligibilityStatus{CanUseFinancialActions: e.approved[u]}, nil
}

func (e *eligibility) RequireFinancial(ctx context.Context, u uuid.UUID) error {
	if el, _ := e.Eligibility(ctx, u); !el.CanUseFinancialActions {
		return contracts.ErrKYCRequired
	}
	return nil
}

type profiles struct {
	mu sync.Mutex
	by map[uuid.UUID]contracts.User
}

func (p *profiles) Profile(_ context.Context, pr contracts.Principal) (*contracts.Profile, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return &contracts.Profile{User: p.by[pr.UserID]}, nil
}

// gated holds every OpenDedicatedAccount call until release, and can
// cancel the caller's context once the provider has answered.
type gated struct {
	*fakes.PaymentProvider
	gate    chan struct{}
	release func()
	waiting atomic.Int32
	cancel  context.CancelFunc
}

func (g *gated) OpenDedicatedAccount(ctx context.Context, in contracts.DedicatedAccountInput) (contracts.DedicatedAccount, error) {
	if g.gate != nil {
		g.waiting.Add(1)
		<-g.gate
	}
	a, err := g.PaymentProvider.OpenDedicatedAccount(ctx, in)
	if g.cancel != nil {
		g.cancel()
	}
	return a, err
}

func (g *gated) hold(t *testing.T) {
	g.gate = make(chan struct{})
	g.release = sync.OnceFunc(func() { close(g.gate) })
	t.Cleanup(g.release)
}

type env struct {
	t        *testing.T
	svc      *Service
	pool     *pgxpool.Pool
	clock    *fakes.Clock
	ledger   *fakeLedger
	provider *gated
	elig     *eligibility
	profiles *profiles
	auditor  *fakes.Auditor
	notifier *fakes.Notifier
	history  *fakes.History
	mux      *http.ServeMux
}

type verifier struct{}

func (verifier) VerifyAccessToken(_ context.Context, token string) (contracts.Principal, error) {
	id, err := uuid.Parse(token)
	if err != nil {
		return contracts.Principal{}, contracts.ErrInvalidSession
	}
	return contracts.Principal{UserID: id, Role: contracts.RoleUser}, nil
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	e := &env{t: t, pool: pool, clock: fakes.NewClock(start), ledger: &fakeLedger{accounts: map[uuid.UUID]contracts.LedgerAccount{}, journals: map[string]contracts.Journal{}},
		provider: &gated{PaymentProvider: fakes.NewPaymentProvider()}, elig: &eligibility{approved: map[uuid.UUID]bool{}},
		profiles: &profiles{by: map[uuid.UUID]contracts.User{}}, auditor: &fakes.Auditor{}, notifier: &fakes.Notifier{}, history: &fakes.History{}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := New(Deps{DB: pool, UoW: database.NewUnitOfWork(pool), Ledger: e.ledger, Payments: e.provider, Closer: e.provider, Eligibility: e.elig,
		Profiles: e.profiles, Auditor: e.auditor, Notifier: e.notifier, History: e.history, Clock: e.clock, IDs: uuid.NewV7, Verifier: verifier{}, Responder: httpx.NewResponder(log), Log: log})
	e.svc = m.service
	e.mux = http.NewServeMux()
	m.RegisterRoutes(e.mux)
	return e
}

// user adds a user, approved or not, with a phone number unless noPhone.
func (e *env) user(approved, noPhone bool) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	phone := "+2348012345678"
	if noPhone {
		phone = ""
	}
	e.profiles.mu.Lock()
	e.profiles.by[id] = contracts.User{ID: id, Email: id.String() + "@example.com", FirstName: "Ada", LastName: "Lovelace", Phone: phone, Country: "NG"}
	e.profiles.mu.Unlock()
	e.elig.mu.Lock()
	e.elig.approved[id] = approved
	e.elig.mu.Unlock()
	return id
}

func (e *env) call(method string, u uuid.UUID) (int, string, contracts.SalaryAccountResponse) {
	e.t.Helper()
	req := httptest.NewRequestWithContext(e.t.Context(), method, "/v1/salary-account", nil)
	req.Header.Set("Authorization", "Bearer "+u.String())
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	var body struct {
		Data  contracts.SalaryAccountResponse `json:"data"`
		Error struct{ Code string }           `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body.Error.Code, body.Data
}

func opens(e *env) int {
	n := 0
	for _, c := range e.provider.Calls() {
		if c == "OpenDedicatedAccount" {
			n++
		}
	}
	return n
}

func step(r contracts.SalaryAccountResponse) string {
	if r.NextStep == nil {
		return ""
	}
	return r.NextStep.Code
}

func TestBlockedBeforeApproval(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(false, false)
	if code, errCode, _ := e.call(http.MethodPost, u); code != http.StatusForbidden || errCode != "kyc_required" {
		t.Errorf("open: %d %s", code, errCode)
	}
	if _, _, got := e.call(http.MethodGet, u); got.Status != contracts.SalaryAccountNotStarted || step(got) != "verify_identity" ||
		got.AccountNumber != nil {
		t.Errorf("get: %+v", got)
	}
	e.svc.OnKYCApproved(t.Context(), u) // a stray announcement can't open it either
	if opens(e) != 0 || e.ledger.count() != 0 {
		t.Error("the provider or the ledger was used")
	}
	v := e.user(true, true)
	if code, errCode, _ := e.call(http.MethodPost, v); code != http.StatusUnprocessableEntity || errCode != "profile_incomplete" {
		t.Errorf("no phone: %d %s", code, errCode)
	}
	if _, _, got := e.call(http.MethodGet, v); step(got) != "open_salary_account" {
		t.Errorf("approved, not opened: %+v", got)
	}
}

func TestOpenIsIdempotent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(true, false)
	for range 3 {
		code, _, got := e.call(http.MethodPost, u)
		if code != http.StatusOK || got.Status != contracts.SalaryAccountActive || got.AccountNumber == nil ||
			*got.AccountNumber != "9000000001" || *got.BankName != "Test Bank" || *got.AccountName != "TEST-MANAGED-ACCOUNT" || got.NextStep != nil {
			t.Fatalf("%d %+v", code, got)
		}
	}
	if opens(e) != 1 || e.ledger.count() != 1 {
		t.Errorf("%d provider calls, %d ledger accounts", opens(e), e.ledger.count())
	}
	a, _ := e.svc.store.get(t.Context(), u)
	la, _ := e.ledger.Account(t.Context(), *a.LedgerID)
	if la.Kind != "salary" || *la.OwnerID != u || *a.CustomerCode != "CUS_fake1" {
		t.Errorf("ledger account %+v, customer %s", la, *a.CustomerCode)
	}
	e.ledger.mu.Lock()
	la.Balance = 50000000
	e.ledger.accounts[la.ID] = la
	e.ledger.mu.Unlock()
	if _, _, got := e.call(http.MethodGet, u); got.Balance != 50000000 {
		t.Errorf("balance %d", got.Balance)
	}
	if done, err := (onboarding{e.svc}).StepDone(t.Context(), u); !done || err != nil {
		t.Errorf("onboarding %v %v", done, err)
	}
	ev := e.auditor.Events()
	if len(ev) != 1 || ev[0].Action != "salary_account.active" || ev[0].ActorID != u {
		t.Errorf("audit %+v", ev)
	}
}

func TestFailuresAreShownAndRetried(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		err    error
		reason string
	}{
		{"provider down", errors.New("paystack: HTTP 500"), reasonUnavailable},
		{"provider refused", contracts.ErrInvalidInput, reasonRefused},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			u := e.user(true, false)
			e.provider.Fail = func(string) error { return tt.err }
			code, _, got := e.call(http.MethodPost, u)
			if code != http.StatusOK || got.Status != contracts.SalaryAccountFailed || got.Reason != tt.reason ||
				step(got) != "retry" || got.AccountNumber != nil {
				t.Fatalf("%d %+v", code, got)
			}
			if _, _, again := e.call(http.MethodGet, u); again.Status != contracts.SalaryAccountFailed {
				t.Errorf("get after failure %+v", again)
			}
			e.provider.Fail = nil
			if _, _, got := e.call(http.MethodPost, u); got.Status != contracts.SalaryAccountActive || got.Reason != "" {
				t.Errorf("retry %+v", got)
			}
			a, _ := e.svc.store.get(t.Context(), u)
			if a.Attempts != 2 || e.ledger.count() != 1 {
				t.Errorf("attempts %d, ledger accounts %d", a.Attempts, e.ledger.count())
			}
		})
	}
}

func waitFor(d time.Duration, cond func() bool) bool {
	for deadline := time.Now().Add(d); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return true
		}
	}
	return cond()
}

func TestConcurrentOpensAskTheProviderOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(true, false)
	e.provider.hold(t)
	first := make(chan contracts.SalaryAccountResponse, 1)
	go func() {
		_, _, got := e.call(http.MethodPost, u)
		first <- got
	}()
	if !waitFor(2*time.Second, func() bool { return e.provider.waiting.Load() == 1 }) {
		t.Fatal("the first open never reached the provider")
	}
	var wg sync.WaitGroup
	others := make([]contracts.SalaryAccountResponse, 3)
	for i := range others {
		wg.Go(func() { _, _, others[i] = e.call(http.MethodPost, u) })
	}
	wg.Wait()
	for _, got := range others {
		if got.Status != contracts.SalaryAccountPending || step(got) != "wait" {
			t.Errorf("while the first is in flight: %+v", got)
		}
	}
	e.provider.release()
	select {
	case got := <-first:
		if got.Status != contracts.SalaryAccountActive {
			t.Errorf("first %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first open never finished")
	}
	if opens(e) != 1 || e.ledger.count() != 1 {
		t.Errorf("%d provider calls, %d ledger accounts", opens(e), e.ledger.count())
	}
}

func TestAStalePendingAttemptCanBeRetried(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(true, false)
	// An attempt that never finished, as after a crash.
	if _, started, err := e.svc.start(t.Context(), u); err != nil || !started {
		t.Fatal(err)
	}
	if _, _, got := e.call(http.MethodPost, u); got.Status != contracts.SalaryAccountPending || opens(e) != 0 {
		t.Fatalf("within the window %+v", got)
	}
	e.clock.Advance(inFlight)
	if _, _, got := e.call(http.MethodPost, u); got.Status != contracts.SalaryAccountActive || opens(e) != 1 {
		t.Errorf("after the window %+v", got)
	}
}

func TestOpenedOnApproval(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(true, false)
	ctx, cancel := context.WithCancel(t.Context())
	e.provider.cancel = cancel // the request ends as soon as the provider answers
	e.svc.OnKYCApproved(ctx, u)
	if _, _, got := e.call(http.MethodGet, u); got.Status != contracts.SalaryAccountActive {
		t.Fatalf("%+v", got)
	}
	ev := e.auditor.Events()
	if len(ev) != 1 || ev[0].ActorType != contracts.ActorSystem || ev[0].ActorID != uuid.Nil {
		t.Errorf("audit %+v", ev)
	}
}

func TestRoutesNeedAuth(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		req := httptest.NewRequestWithContext(t.Context(), m, "/v1/salary-account", nil)
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d", m, rec.Code)
		}
	}
}
