package payins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

type people struct {
	mu       sync.Mutex
	users    map[uuid.UUID]contracts.User
	approved map[uuid.UUID]bool
}

func (p *people) Profile(_ context.Context, pr contracts.Principal) (*contracts.Profile, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	u, ok := p.users[pr.UserID]
	if !ok {
		return nil, contracts.ErrUserNotFound
	}
	return &contracts.Profile{User: u}, nil
}

func (p *people) Eligibility(_ context.Context, id uuid.UUID) (contracts.EligibilityStatus, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.approved[id] {
		return contracts.EligibilityStatus{Status: contracts.KYCStatus("approved"), CanUseFinancialActions: true}, nil
	}
	return contracts.EligibilityStatus{Status: contracts.KYCStatus("not_started")}, nil
}

func (p *people) RequireFinancial(context.Context, uuid.UUID) error { return nil }

func (p *people) Eligibilities(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]contracts.EligibilityStatus, error) {
	out := map[uuid.UUID]contracts.EligibilityStatus{}
	for _, id := range ids {
		out[id], _ = p.Eligibility(ctx, id)
	}
	return out, nil
}

func (p *people) CountApproved(context.Context) (int, error) { return 0, nil }

// salary stands in for the salary module: record plays the provider event
// reaching it and the income being recorded.
type salary struct {
	mu       sync.Mutex
	accounts map[uuid.UUID]contracts.SalaryAccountStatus
	incomes  map[string]contracts.SalaryIncome
}

func (s *salary) Account(_ context.Context, id uuid.UUID) (contracts.SalaryAccountResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.accounts[id]
	if !ok {
		st = contracts.SalaryAccountNotStarted
	}
	return contracts.SalaryAccountResponse{Status: st}, nil
}

func (s *salary) AccountStatuses(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]contracts.SalaryAccountStatus, error) {
	out := map[uuid.UUID]contracts.SalaryAccountStatus{}
	for _, id := range ids {
		a, _ := s.Account(ctx, id)
		out[id] = a.Status
	}
	return out, nil
}

func (s *salary) Received(context.Context) (contracts.SalaryTotals, error) {
	return contracts.SalaryTotals{}, nil
}

func (s *salary) IncomeByReference(_ context.Context, ref string) (*contracts.SalaryIncome, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	in, ok := s.incomes[ref]
	if !ok {
		return nil, nil
	}
	return &in, nil
}

func (s *salary) record(userID uuid.UUID, ref string, amount int64) contracts.SalaryIncome {
	s.mu.Lock()
	defer s.mu.Unlock()
	in := contracts.SalaryIncome{ID: uuid.Must(uuid.NewV7()), UserID: userID, Amount: amount, Reference: ref, PaidAt: start,
		JournalID: uuid.Must(uuid.NewV7()), RecordedAt: start}
	s.incomes[ref] = in
	return in
}

type rules struct{ active []contracts.RuleResponse }

func (r rules) ActiveRules(context.Context, uuid.UUID) ([]contracts.RuleResponse, error) {
	return append([]contracts.RuleResponse{}, r.active...), nil
}

// keys stands in for the idempotency middleware: it only insists on a key.
type keys struct{}

func (keys) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(contracts.IdempotencyKeyHeader) == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// verifier reads "admin:<id>" or "<id>" tokens.
type verifier struct{}

func (verifier) VerifyAccessToken(_ context.Context, token string) (contracts.Principal, error) {
	role := contracts.RoleUser
	if rest, ok := strings.CutPrefix(token, "admin:"); ok {
		role, token = contracts.RoleAdmin, rest
	}
	id, err := uuid.Parse(token)
	if err != nil {
		return contracts.Principal{}, contracts.ErrInvalidSession
	}
	return contracts.Principal{UserID: id, Role: role}, nil
}

type env struct {
	t        *testing.T
	pool     *pgxpool.Pool
	people   *people
	salary   *salary
	provider *fakes.PaymentProvider
	auditor  *fakes.Auditor
	clock    *fakes.Clock
	mux      *http.ServeMux
	service  *Service
	admin    uuid.UUID
	rule     contracts.RuleResponse
	runs     *runs
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	e := &env{t: t, pool: pool, people: &people{users: map[uuid.UUID]contracts.User{}, approved: map[uuid.UUID]bool{}},
		salary:   &salary{accounts: map[uuid.UUID]contracts.SalaryAccountStatus{}, incomes: map[string]contracts.SalaryIncome{}},
		provider: fakes.NewPaymentProvider(), auditor: &fakes.Auditor{}, clock: fakes.NewClock(start), admin: uuid.Must(uuid.NewV7())}
	name := "Rent"
	e.rule = contracts.RuleResponse{ID: uuid.Must(uuid.NewV7()), Name: "Rent", Method: contracts.RulePercentage, Priority: 1,
		Status: contracts.RuleActive, Destination: contracts.RuleDestination{Type: contracts.RuleToWallet, ID: uuid.Must(uuid.NewV7()), Name: &name}}
	e.runs = &runs{byIncome: map[uuid.UUID]contracts.SplitRunResponse{}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := New(Deps{DB: pool, UoW: database.NewUnitOfWork(pool), Profiles: e.people, Eligibility: e.people, Salary: e.salary, KYC: e.people, Salaries: e.salary,
		Rules: rules{[]contracts.RuleResponse{e.rule}}, Runs: e.runs, Charges: e.provider, Payments: e.provider, Idempotency: keys{},
		Auditor: e.auditor, Clock: e.clock, IDs: uuid.NewV7, Verifier: verifier{}, Responder: httpx.NewResponder(log), Log: log})
	e.service = m.service
	e.mux = http.NewServeMux()
	m.RegisterRoutes(e.mux)
	return e
}

// user adds a customer: approved or not, with a salary account in this
// state ("" for none).
func (e *env) user(approved bool, account contracts.SalaryAccountStatus) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	e.people.mu.Lock()
	e.people.users[id] = contracts.User{ID: id, FirstName: "Ada", LastName: "Lovelace", Email: id.String() + "@example.com", Role: contracts.RoleUser}
	e.people.approved[id] = approved
	e.people.mu.Unlock()
	if account != "" {
		e.salary.mu.Lock()
		e.salary.accounts[id] = account
		e.salary.mu.Unlock()
	}
	return id
}

type reply struct {
	status int
	code   string
	fields map[string]string
	raw    json.RawMessage
	header http.Header
}

func (e *env) do(method, path, token string, body any) reply {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequestWithContext(e.t.Context(), method, path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(contracts.IdempotencyKeyHeader, uuid.NewString())
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	var out struct {
		Data  json.RawMessage `json:"data"`
		Error struct {
			Code   string            `json:"code"`
			Fields map[string]string `json:"fields"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return reply{status: rec.Code, code: out.Error.Code, fields: out.Error.Fields, raw: out.Data, header: rec.Header()}
}

func (e *env) adminToken() string { return "admin:" + e.admin.String() }

func (e *env) create(userID uuid.UUID, amount int64) (contracts.PayinResponse, reply) {
	e.t.Helper()
	r := e.do(http.MethodPost, "/v1/admin/payins", e.adminToken(), contracts.CreatePayinRequest{UserID: userID, Amount: amount})
	var p contracts.PayinResponse
	if r.status == http.StatusCreated {
		_ = json.Unmarshal(r.raw, &p)
	}
	return p, r
}

func (e *env) get(id uuid.UUID) contracts.PayinResponse {
	e.t.Helper()
	r := e.do(http.MethodGet, "/v1/admin/payins/"+id.String(), e.adminToken(), nil)
	if r.status != http.StatusOK {
		e.t.Fatalf("get: %d %s", r.status, r.code)
	}
	var p contracts.PayinResponse
	_ = json.Unmarshal(r.raw, &p)
	return p
}

func (e *env) rows() int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(e.t.Context(), `SELECT count(*) FROM payins.payins`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestEligibility(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ok := e.user(true, contracts.SalaryAccountActive)
	for _, tc := range []struct {
		name     string
		id       uuid.UUID
		eligible bool
		block    string
	}{
		{"verified with an active account", ok, true, ""},
		{"not verified", e.user(false, contracts.SalaryAccountActive), false, "payin_kyc_required"},
		{"verified, no account", e.user(true, ""), false, "payin_no_salary_account"},
		{"verified, account pending", e.user(true, contracts.SalaryAccountPending), false, "payin_no_salary_account"},
		{"verified, account failed", e.user(true, contracts.SalaryAccountFailed), false, "payin_no_salary_account"},
		{"neither", e.user(false, ""), false, "payin_kyc_required"},
	} {
		r := e.do(http.MethodGet, "/v1/admin/users/"+tc.id.String()+"/payin-eligibility", e.adminToken(), nil)
		var got contracts.PayinEligibilityResponse
		_ = json.Unmarshal(r.raw, &got)
		block := ""
		if got.Block != nil {
			block = got.Block.Code
			if got.Block.Message == "" {
				t.Errorf("%s: no message", tc.name)
			}
		}
		if r.status != http.StatusOK || got.Eligible != tc.eligible || block != tc.block || got.User.ID != tc.id ||
			got.User.FirstName != "Ada" || len(got.ActiveRules) != 1 || got.ActiveRules[0].ID != e.rule.ID {
			t.Errorf("%s: %d %+v", tc.name, r.status, got)
		}
	}
	r := e.do(http.MethodGet, "/v1/admin/users/"+ok.String()+"/payin-eligibility", e.adminToken(), nil)
	if !strings.Contains(string(r.raw), `"block":null`) {
		t.Errorf("an eligible user's block isn't null: %s", r.raw)
	}
	adminUser := uuid.Must(uuid.NewV7())
	e.people.users[adminUser] = contracts.User{ID: adminUser, Role: contracts.RoleAdmin}
	for _, id := range []string{uuid.NewString(), adminUser.String(), "nope"} {
		if r := e.do(http.MethodGet, "/v1/admin/users/"+id+"/payin-eligibility", e.adminToken(), nil); r.status != http.StatusNotFound ||
			r.code != "user_not_found" {
			t.Errorf("%s: %d %s", id, r.status, r.code)
		}
	}
}

func TestPayinConfirmedOnlyByTheIncome(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(true, contracts.SalaryAccountActive)
	p, r := e.create(u, 50_000_000)
	if r.status != http.StatusCreated || r.header.Get("Location") != "/v1/admin/payins/"+p.ID.String() {
		t.Fatalf("create: %d %s %v", r.status, r.code, r.fields)
	}
	if p.Status != contracts.PayinProcessing || p.ProviderStatus != "success" || p.Income != nil || p.Split != nil ||
		p.UserID != u || p.Amount != 50_000_000 || p.InitiatedBy != e.admin || p.Reference != "payin-"+p.ID.String() {
		t.Errorf("created: %+v", p)
	}
	if !strings.Contains(string(r.raw), `"income":null`) || !strings.Contains(string(r.raw), `"split":null`) {
		t.Errorf("income and split aren't null: %s", r.raw)
	}
	// The charge went to the user's provider customer, for the amount.
	tx, err := e.provider.VerifyTransaction(t.Context(), p.Reference)
	if err != nil || tx.Amount != 50_000_000 {
		t.Errorf("provider payment: %+v %v", tx, err)
	}
	// Paid with the provider, but nothing recorded yet: still processing.
	if got := e.get(p.ID); got.Status != contracts.PayinProcessing || got.Income != nil {
		t.Errorf("before the income: %+v", got)
	}

	in := e.salary.record(u, p.Reference, 50_000_000)
	got := e.get(p.ID)
	if got.Status != contracts.PayinConfirmed || got.Income == nil || got.Income.ID != in.ID || got.Income.JournalID != in.JournalID {
		t.Errorf("after the income: %+v", got)
	}
	ev := e.auditor.Events()
	if len(ev) != 1 || ev[0].Action != "payin.initiated" || ev[0].ActorType != contracts.ActorAdmin || ev[0].ActorID != e.admin ||
		ev[0].EntityID != p.ID || ev[0].Metadata["user_id"] != u.String() || ev[0].Metadata["amount_kobo"] != "50000000" {
		t.Errorf("audit: %+v", ev)
	}

	r = e.do(http.MethodGet, "/v1/admin/payins", e.adminToken(), nil)
	var list contracts.PayinListResponse
	_ = json.Unmarshal(r.raw, &list)
	if r.status != http.StatusOK || len(list.Payins) != 1 || list.Payins[0].Status != contracts.PayinConfirmed {
		t.Errorf("list: %d %+v", r.status, list)
	}
}

func TestIneligibleUsersAreRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, tc := range []struct {
		name   string
		id     uuid.UUID
		status int
		code   string
	}{
		{"not verified", e.user(false, contracts.SalaryAccountActive), http.StatusUnprocessableEntity, "payin_kyc_required"},
		{"no salary account", e.user(true, ""), http.StatusUnprocessableEntity, "payin_no_salary_account"},
		{"pending salary account", e.user(true, contracts.SalaryAccountPending), http.StatusUnprocessableEntity, "payin_no_salary_account"},
		{"unknown user", uuid.Must(uuid.NewV7()), http.StatusNotFound, "user_not_found"},
	} {
		if _, r := e.create(tc.id, 50_000_000); r.status != tc.status || r.code != tc.code {
			t.Errorf("%s: %d %s", tc.name, r.status, r.code)
		}
	}
	if n := e.rows(); n != 0 {
		t.Errorf("%d pay-ins recorded", n)
	}
	if calls := e.provider.Calls(); len(calls) != 0 {
		t.Errorf("the provider was called: %v", calls)
	}
	if len(e.auditor.Events()) != 0 {
		t.Error("audited")
	}
}

func TestInvalidPayins(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(true, contracts.SalaryAccountActive)
	for _, tc := range []struct {
		name  string
		req   contracts.CreatePayinRequest
		field string
	}{
		{"no user", contracts.CreatePayinRequest{Amount: 50_000_000}, "user_id"},
		{"zero", contracts.CreatePayinRequest{UserID: u}, "amount"},
		{"negative", contracts.CreatePayinRequest{UserID: u, Amount: -1}, "amount"},
		{"under ₦100", contracts.CreatePayinRequest{UserID: u, Amount: minAmount - 1}, "amount"},
		{"over ₦10m", contracts.CreatePayinRequest{UserID: u, Amount: maxAmount + 1}, "amount"},
	} {
		r := e.do(http.MethodPost, "/v1/admin/payins", e.adminToken(), tc.req)
		if r.status != http.StatusBadRequest || r.code != "invalid_input" || r.fields[tc.field] == "" {
			t.Errorf("%s: %d %s %v", tc.name, r.status, r.code, r.fields)
		}
	}
	for _, amount := range []int64{minAmount, maxAmount} {
		if _, r := e.create(u, amount); r.status != http.StatusCreated {
			t.Errorf("%d: %d %s", amount, r.status, r.code)
		}
	}
	if r := e.do(http.MethodPost, "/v1/admin/payins", e.adminToken(), map[string]any{"user_id": u, "amount": 50000, "extra": 1}); r.status != http.StatusBadRequest {
		t.Errorf("unknown field: %d", r.status)
	}
}

func TestProviderOutcomes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		status    string
		fail      error
		want      contracts.PayinStatus
		provider  string
		hasReason bool
	}{
		{"declined", "failed", nil, contracts.PayinFailed, "failed", true},
		{"stuck waiting for an OTP", "send_otp", nil, contracts.PayinFailed, "send_otp", true},
		{"pending", "pending", nil, contracts.PayinProcessing, "pending", false},
		{"refused", "", contracts.ErrBusinessRule, contracts.PayinFailed, "refused", true},
		{"no answer", "", errors.New("timeout"), contracts.PayinProcessing, "unknown", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			u := e.user(true, contracts.SalaryAccountActive)
			e.provider.ChargeStatus = tc.status
			if tc.fail != nil {
				e.provider.Fail = func(op string) error {
					if op == "ChargeTestPayin" {
						return tc.fail
					}
					return nil
				}
			}
			p, r := e.create(u, 50_000_000)
			if r.status != http.StatusCreated || p.Status != tc.want || p.ProviderStatus != tc.provider || (p.Reason != "") != tc.hasReason {
				t.Errorf("%d %+v", r.status, p)
			}
			// An unknown outcome is still recorded, for verify to settle.
			if e.rows() != 1 {
				t.Errorf("rows = %d", e.rows())
			}
		})
	}
}

func TestOpeningAProcessingPayinChecksWithTheProvider(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(true, contracts.SalaryAccountActive)
	e.provider.Fail = func(op string) error {
		if op == "ChargeTestPayin" {
			return errors.New("timeout")
		}
		return nil
	}
	p, _ := e.create(u, 50_000_000)
	if p.Status != contracts.PayinProcessing || p.ProviderStatus != "unknown" {
		t.Fatalf("%+v", p)
	}
	// The provider never got it: nothing to settle yet.
	if got := e.get(p.ID); got.Status != contracts.PayinProcessing || got.ProviderStatus != "unknown" {
		t.Errorf("not found at the provider: %+v", got)
	}
	// The provider has it, declined.
	e.provider.AddPayment(contracts.Transaction{Reference: p.Reference, Status: "abandoned", Amount: 50_000_000})
	e.clock.Advance(time.Minute)
	got := e.get(p.ID)
	if got.Status != contracts.PayinFailed || got.ProviderStatus != "abandoned" || got.Reason == "" || !got.UpdatedAt.Equal(start.Add(time.Minute)) {
		t.Errorf("declined: %+v", got)
	}
	// Failed stays failed, even if an income turns up later.
	e.salary.record(u, p.Reference, 50_000_000)
	if got := e.get(p.ID); got.Status != contracts.PayinFailed {
		t.Errorf("after a stray income: %+v", got)
	}
}

func TestListFilterAndOrder(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a, b := e.user(true, contracts.SalaryAccountActive), e.user(true, contracts.SalaryAccountActive)
	first, _ := e.create(a, 10_000)
	e.clock.Advance(time.Minute)
	second, _ := e.create(b, 20_000)
	e.clock.Advance(time.Minute)
	third, _ := e.create(a, 30_000)
	ids := func(path string) []uuid.UUID {
		r := e.do(http.MethodGet, path, e.adminToken(), nil)
		var l contracts.PayinListResponse
		_ = json.Unmarshal(r.raw, &l)
		var out []uuid.UUID
		for _, p := range l.Payins {
			out = append(out, p.ID)
		}
		return out
	}
	if got := ids("/v1/admin/payins"); len(got) != 3 || got[0] != third.ID || got[1] != second.ID || got[2] != first.ID {
		t.Errorf("all: %v", got)
	}
	if got := ids("/v1/admin/payins?user_id=" + a.String()); len(got) != 2 || got[0] != third.ID || got[1] != first.ID {
		t.Errorf("one user: %v", got)
	}
	if r := e.do(http.MethodGet, "/v1/admin/payins?user_id=nope", e.adminToken(), nil); r.status != http.StatusBadRequest || r.fields["user_id"] == "" {
		t.Errorf("bad filter: %d %v", r.status, r.fields)
	}
	if r := e.do(http.MethodGet, "/v1/admin/payins", e.adminToken(), nil); r.status != http.StatusOK {
		t.Error(r.status)
	}
	fresh := newEnv(t)
	if r := fresh.do(http.MethodGet, "/v1/admin/payins", fresh.adminToken(), nil); string(r.raw) != `{"payins":[]}` {
		t.Errorf("empty: %s", r.raw)
	}
	for _, path := range []string{"/v1/admin/payins/" + uuid.NewString(), "/v1/admin/payins/nope"} {
		if r := e.do(http.MethodGet, path, e.adminToken(), nil); r.status != http.StatusNotFound || r.code != "payin_not_found" {
			t.Errorf("%s: %d %s", path, r.status, r.code)
		}
	}
}

func TestAdminsOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(true, contracts.SalaryAccountActive)
	p, _ := e.create(u, 50_000)
	routes := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/v1/admin/users/" + u.String() + "/payin-eligibility", nil},
		{http.MethodPost, "/v1/admin/payins", contracts.CreatePayinRequest{UserID: u, Amount: 50_000}},
		{http.MethodGet, "/v1/admin/payins", nil},
		{http.MethodGet, "/v1/admin/payins/" + p.ID.String(), nil},
	}
	for _, rt := range routes {
		if r := e.do(rt.method, rt.path, u.String(), rt.body); r.status != http.StatusForbidden || r.code != "admin_required" {
			t.Errorf("customer %s %s: %d %s", rt.method, rt.path, r.status, r.code)
		}
		if r := e.do(rt.method, rt.path, "", rt.body); r.status != http.StatusUnauthorized {
			t.Errorf("anonymous %s %s: %d", rt.method, rt.path, r.status)
		}
	}
	if e.rows() != 1 {
		t.Errorf("rows = %d", e.rows())
	}
	// A money route without an Idempotency-Key never reaches the service.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/admin/payins",
		strings.NewReader(`{"user_id":"`+u.String()+`","amount":50000}`))
	req.Header.Set("Authorization", "Bearer "+e.adminToken())
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || e.rows() != 1 {
		t.Errorf("no key: %d, rows %d", rec.Code, e.rows())
	}
}
