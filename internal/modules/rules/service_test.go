package rules

import (
	"bytes"
	"context"
	"encoding/json"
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

type destinations struct {
	mu   sync.Mutex
	kind contracts.RuleDestinationType
	// id -> owner and name; a missing id is deleted or never existed.
	by map[uuid.UUID]struct {
		owner uuid.UUID
		name  string
	}
}

func (d *destinations) lookup(userID, id uuid.UUID) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	v, ok := d.by[id]
	return v.name, ok && v.owner == userID
}

type wallets struct{ *destinations }

func (w wallets) Get(_ context.Context, userID, id uuid.UUID) (contracts.Wallet, error) {
	name, ok := w.lookup(userID, id)
	if !ok {
		return contracts.Wallet{}, contracts.ErrWalletNotFound
	}
	return contracts.Wallet{ID: id, UserID: userID, Name: name}, nil
}

type beneficiaries struct{ *destinations }

func (b beneficiaries) Get(_ context.Context, userID, id uuid.UUID) (contracts.Beneficiary, error) {
	name, ok := b.lookup(userID, id)
	if !ok {
		return contracts.Beneficiary{}, contracts.ErrBeneficiaryNotFound
	}
	return contracts.Beneficiary{ID: id, UserID: userID, Name: name}, nil
}

func (beneficiaries) Snapshot(context.Context, uuid.UUID, uuid.UUID) (contracts.Beneficiary, error) {
	return contracts.Beneficiary{}, contracts.ErrBeneficiaryNotFound
}

type verifier struct{}

func (verifier) VerifyAccessToken(_ context.Context, token string) (contracts.Principal, error) {
	id, err := uuid.Parse(token)
	if err != nil {
		return contracts.Principal{}, contracts.ErrInvalidSession
	}
	return contracts.Principal{UserID: id, Role: contracts.RoleUser}, nil
}

type env struct {
	t       *testing.T
	clock   *fakes.Clock
	wallets *destinations
	benefs  *destinations
	auditor *fakes.Auditor
	mux     *http.ServeMux
	pool    *pgxpool.Pool
	svc     *Service
	alloc   *allocator
	kyc     *kyc
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	e := &env{pool: pool, t: t, clock: fakes.NewClock(start), auditor: &fakes.Auditor{}, alloc: &allocator{}, kyc: &kyc{approved: map[uuid.UUID]bool{}},
		wallets: &destinations{kind: contracts.RuleToWallet, by: map[uuid.UUID]struct {
			owner uuid.UUID
			name  string
		}{}},
		benefs: &destinations{kind: contracts.RuleToBeneficiary, by: map[uuid.UUID]struct {
			owner uuid.UUID
			name  string
		}{}}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := New(Deps{DB: pool, UoW: database.NewUnitOfWork(pool), Wallets: wallets{e.wallets}, Beneficiaries: beneficiaries{e.benefs},
		Auditor: e.auditor, Clock: e.clock, IDs: uuid.NewV7, Allocate: e.alloc.allocate, Eligibility: e.kyc, Verifier: verifier{}, Responder: httpx.NewResponder(log)})
	e.svc = m.service
	e.mux = http.NewServeMux()
	m.RegisterRoutes(e.mux)
	return e
}

// add gives owner a wallet or beneficiary and returns its id.
func (e *env) add(d *destinations, owner uuid.UUID, name string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	d.mu.Lock()
	d.by[id] = struct {
		owner uuid.UUID
		name  string
	}{owner, name}
	d.mu.Unlock()
	return id
}

func (e *env) remove(d *destinations, id uuid.UUID) {
	d.mu.Lock()
	delete(d.by, id)
	d.mu.Unlock()
}

type reply struct {
	status int
	code   string
	fields map[string]string
	raw    json.RawMessage
	header http.Header
}

func (e *env) do(method, path string, u uuid.UUID, body any) reply {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequestWithContext(e.t.Context(), method, path, rd)
	req.Header.Set("Authorization", "Bearer "+u.String())
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	var env struct {
		Data  json.RawMessage `json:"data"`
		Error struct {
			Code   string            `json:"code"`
			Fields map[string]string `json:"fields"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	return reply{status: rec.Code, code: env.Error.Code, fields: env.Error.Fields, raw: env.Data, header: rec.Header()}
}

func (e *env) create(u uuid.UUID, req contracts.CreateRuleRequest) (contracts.RuleResponse, reply) {
	e.t.Helper()
	r := e.do(http.MethodPost, "/v1/rules", u, req)
	var out contracts.RuleResponse
	if r.status == http.StatusCreated {
		if err := json.Unmarshal(r.raw, &out); err != nil {
			e.t.Fatal(err)
		}
	}
	return out, r
}

func ptr[T any](v T) *T { return &v }

func fixed(to contracts.RuleDestinationType, id uuid.UUID, amount int64, priority int) contracts.CreateRuleRequest {
	return contracts.CreateRuleRequest{Name: "Rule", DestinationType: to, DestinationID: id, Method: contracts.RuleFixed,
		Amount: ptr(amount), Priority: priority}
}

func percent(to contracts.RuleDestinationType, id uuid.UUID, bp, priority int) contracts.CreateRuleRequest {
	return contracts.CreateRuleRequest{Name: "Rule", DestinationType: to, DestinationID: id, Method: contracts.RulePercentage,
		BasisPoints: ptr(bp), Priority: priority}
}

func TestCreate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	w := e.add(e.wallets, u, "Rent")
	b := e.add(e.benefs, u, "Mum")

	req := fixed(contracts.RuleToWallet, w, 5_000_000, 2)
	req.Name = "  Rent money  "
	got, r := e.create(u, req)
	if r.status != http.StatusCreated || r.header.Get("Location") != "/v1/rules/"+got.ID.String() {
		t.Fatalf("fixed: %d %s %v", r.status, r.code, r.header)
	}
	want := contracts.RuleResponse{ID: got.ID, Name: "Rent money", Method: contracts.RuleFixed, Amount: ptr[int64](5_000_000),
		Priority: 2, Status: contracts.RuleDraft, CreatedAt: start, UpdatedAt: start,
		Destination: contracts.RuleDestination{Type: contracts.RuleToWallet, ID: w, Name: ptr("Rent")}}
	if !equal(got, want) {
		t.Errorf("fixed rule\n got %+v\nwant %+v", got, want)
	}

	got, r = e.create(u, percent(contracts.RuleToBeneficiary, b, 2500, 1))
	if r.status != http.StatusCreated || got.Method != contracts.RulePercentage || got.BasisPoints == nil || *got.BasisPoints != 2500 ||
		got.Amount != nil || got.Status != contracts.RuleDraft || *got.Destination.Name != "Mum" {
		t.Errorf("percentage rule: %d %+v", r.status, got)
	}

	if n := len(e.auditor.Events()); n != 2 {
		t.Fatalf("audit events = %d, want 2", n)
	}
	ev := e.auditor.Events()[1]
	if ev.Action != "rule.created" || ev.ActorID != u || ev.EntityID != got.ID || ev.Metadata["method"] != "percentage" {
		t.Errorf("audit: %+v", ev)
	}
}

func equal(a, b contracts.RuleResponse) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func TestOneRulePerDestination(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	w := e.add(e.wallets, u, "Rent")
	first, _ := e.create(u, fixed(contracts.RuleToWallet, w, 100, 1))
	if _, r := e.create(u, percent(contracts.RuleToWallet, w, 1000, 3)); r.status != http.StatusConflict || r.code != "rule_exists" {
		t.Errorf("second rule: %d %s", r.status, r.code)
	}

	// The check a form opened from the wallet makes points at the rule.
	r := e.do(http.MethodGet, "/v1/rules/destination?type=wallet&id="+w.String(), u, nil)
	var check contracts.RuleDestinationCheck
	_ = json.Unmarshal(r.raw, &check)
	if r.status != http.StatusOK || check.CanCreate || check.Rule == nil || check.Rule.ID != first.ID || *check.Destination.Name != "Rent" {
		t.Errorf("check: %d %+v", r.status, check)
	}
}

func TestConcurrentCreatesForOneDestination(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	w := e.add(e.wallets, u, "Rent")
	const n = 8
	statuses := make(chan int, n)
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			_, r := e.create(u, fixed(contracts.RuleToWallet, w, 100, 1))
			statuses <- r.status
		})
	}
	wg.Wait()
	close(statuses)
	count := map[int]int{}
	for s := range statuses {
		count[s]++
	}
	if count[http.StatusCreated] != 1 || count[http.StatusConflict] != n-1 {
		t.Errorf("statuses = %v, want one 201 and %d 409", count, n-1)
	}
}

func TestDestinationOwnership(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	theirWallet := e.add(e.wallets, other, "Theirs")
	theirBenef := e.add(e.benefs, other, "Theirs")
	gone := e.add(e.wallets, u, "Gone")
	e.remove(e.wallets, gone)
	// A wallet id sent as a beneficiary is looked up as a beneficiary.
	mine := e.add(e.wallets, u, "Mine")

	for _, tc := range []struct {
		name string
		req  contracts.CreateRuleRequest
		code string
	}{
		{"someone else's wallet", fixed(contracts.RuleToWallet, theirWallet, 100, 1), "wallet_not_found"},
		{"someone else's beneficiary", fixed(contracts.RuleToBeneficiary, theirBenef, 100, 1), "beneficiary_not_found"},
		{"deleted wallet", fixed(contracts.RuleToWallet, gone, 100, 1), "wallet_not_found"},
		{"wrong type", fixed(contracts.RuleToBeneficiary, mine, 100, 1), "beneficiary_not_found"},
	} {
		if _, r := e.create(u, tc.req); r.status != http.StatusNotFound || r.code != tc.code {
			t.Errorf("%s: %d %s", tc.name, r.status, tc.code)
		}
	}
	r := e.do(http.MethodGet, "/v1/rules/destination?type=wallet&id="+theirWallet.String(), u, nil)
	if r.status != http.StatusNotFound || r.code != "wallet_not_found" {
		t.Errorf("check someone else's wallet: %d %s", r.status, r.code)
	}
	if n := len(e.auditor.Events()); n != 0 {
		t.Errorf("audit events = %d", n)
	}
}

func TestInvalidValues(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	w := e.add(e.wallets, u, "Rent")
	ok := func() contracts.CreateRuleRequest { return fixed(contracts.RuleToWallet, w, 100, 1) }
	with := func(f func(*contracts.CreateRuleRequest)) contracts.CreateRuleRequest {
		r := ok()
		f(&r)
		return r
	}
	for _, tc := range []struct {
		name  string
		req   contracts.CreateRuleRequest
		field string
	}{
		{"no name", with(func(r *contracts.CreateRuleRequest) { r.Name = "   " }), "name"},
		{"long name", with(func(r *contracts.CreateRuleRequest) { r.Name = strings.Repeat("é", 101) }), "name"},
		{"control character", with(func(r *contracts.CreateRuleRequest) { r.Name = "Rent\x00" }), "name"},
		{"no destination type", with(func(r *contracts.CreateRuleRequest) { r.DestinationType = "" }), "destination_type"},
		{"unknown destination type", with(func(r *contracts.CreateRuleRequest) { r.DestinationType = "card" }), "destination_type"},
		{"no destination", with(func(r *contracts.CreateRuleRequest) { r.DestinationID = uuid.Nil }), "destination_id"},
		{"no method", with(func(r *contracts.CreateRuleRequest) { r.Method = "" }), "method"},
		{"unknown method", with(func(r *contracts.CreateRuleRequest) { r.Method = "remainder" }), "method"},
		{"fixed without amount", with(func(r *contracts.CreateRuleRequest) { r.Amount = nil }), "amount"},
		{"zero amount", with(func(r *contracts.CreateRuleRequest) { r.Amount = ptr[int64](0) }), "amount"},
		{"negative amount", with(func(r *contracts.CreateRuleRequest) { r.Amount = ptr[int64](-500) }), "amount"},
		{"amount over the cap", with(func(r *contracts.CreateRuleRequest) { r.Amount = ptr[int64](maxAmount + 1) }), "amount"},
		{"fixed with basis points", with(func(r *contracts.CreateRuleRequest) { r.BasisPoints = ptr(100) }), "basis_points"},
		{"percentage without basis points", percent(contracts.RuleToWallet, w, 0, 1), "basis_points"},
		{"over 100%", percent(contracts.RuleToWallet, w, 10001, 1), "basis_points"},
		{"negative percentage", percent(contracts.RuleToWallet, w, -1, 1), "basis_points"},
		{"percentage with amount", with(func(r *contracts.CreateRuleRequest) {
			*r = percent(contracts.RuleToWallet, w, 100, 1)
			r.Amount = ptr[int64](100)
		}), "amount"},
		{"priority 0", with(func(r *contracts.CreateRuleRequest) { r.Priority = 0 }), "priority"},
		{"priority 11", with(func(r *contracts.CreateRuleRequest) { r.Priority = 11 }), "priority"},
	} {
		if _, r := e.create(u, tc.req); r.status != http.StatusBadRequest || r.code != "invalid_input" || r.fields[tc.field] == "" {
			t.Errorf("%s: %d %s %v", tc.name, r.status, r.code, r.fields)
		}
	}
	if _, r := e.create(u, fixed(contracts.RuleToWallet, w, maxAmount, 10)); r.status != http.StatusCreated {
		t.Errorf("largest amount at priority 10: %d %s %v", r.status, r.code, r.fields)
	}
}

func TestPercentagesCappedAt100(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	ws := make([]uuid.UUID, 4)
	for i := range ws {
		ws[i] = e.add(e.wallets, u, "W")
	}
	if _, r := e.create(u, percent(contracts.RuleToWallet, ws[0], 6000, 1)); r.status != http.StatusCreated {
		t.Fatal(r.code)
	}
	if _, r := e.create(u, fixed(contracts.RuleToWallet, ws[1], 999_999_999, 1)); r.status != http.StatusCreated {
		t.Fatal("fixed rules don't count toward 100%:", r.code)
	}
	if _, r := e.create(u, percent(contracts.RuleToWallet, ws[2], 4001, 1)); r.status != http.StatusUnprocessableEntity ||
		r.code != "rule_percentages_over_100" {
		t.Errorf("60%% + 40.01%%: %d %s", r.status, r.code)
	}
	if _, r := e.create(u, percent(contracts.RuleToWallet, ws[2], 4000, 1)); r.status != http.StatusCreated {
		t.Errorf("60%% + 40%% is exactly 100%%: %d %s", r.status, r.code)
	}
	ow := e.add(e.wallets, other, "W")
	if _, r := e.create(other, percent(contracts.RuleToWallet, ow, 10000, 1)); r.status != http.StatusCreated {
		t.Errorf("another user's total is separate: %d %s", r.status, r.code)
	}
}

func TestConcurrentPercentagesStayUnder100(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	const n = 6
	var wg sync.WaitGroup
	created := make(chan bool, n)
	for range n {
		w := e.add(e.wallets, u, "W")
		wg.Go(func() {
			_, r := e.create(u, percent(contracts.RuleToWallet, w, 3000, 1))
			created <- r.status == http.StatusCreated
		})
	}
	wg.Wait()
	close(created)
	ok := 0
	for c := range created {
		if c {
			ok++
		}
	}
	if ok != 3 {
		t.Errorf("%d rules of 30%% were created, want 3", ok)
	}
}

func TestRuleLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	for i := range maxRules {
		if _, r := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "W"), 100, 1)); r.status != http.StatusCreated {
			t.Fatalf("rule %d: %d %s", i, r.status, r.code)
		}
	}
	if _, r := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "W"), 100, 1)); r.status != http.StatusUnprocessableEntity ||
		r.code != "too_many_rules" {
		t.Errorf("rule 51: %d %s", r.status, r.code)
	}
}

func TestListAndGet(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	w1, w2, w3 := e.add(e.wallets, u, "One"), e.add(e.wallets, u, "Two"), e.add(e.wallets, u, "Three")
	b := e.add(e.benefs, u, "Mum")
	late, _ := e.create(u, fixed(contracts.RuleToWallet, w1, 100, 5))
	e.clock.Advance(time.Minute)
	firstAt3, _ := e.create(u, fixed(contracts.RuleToWallet, w2, 100, 3))
	e.clock.Advance(time.Minute)
	secondAt3, _ := e.create(u, fixed(contracts.RuleToBeneficiary, b, 100, 3))
	e.clock.Advance(time.Minute)
	top, _ := e.create(u, percent(contracts.RuleToWallet, w3, 100, 1))
	e.create(other, fixed(contracts.RuleToWallet, e.add(e.wallets, other, "X"), 100, 1))
	e.remove(e.benefs, b)

	r := e.do(http.MethodGet, "/v1/rules", u, nil)
	var list contracts.RuleListResponse
	_ = json.Unmarshal(r.raw, &list)
	var ids []uuid.UUID
	for _, x := range list.Rules {
		ids = append(ids, x.ID)
	}
	want := []uuid.UUID{top.ID, firstAt3.ID, secondAt3.ID, late.ID}
	if r.status != http.StatusOK || len(ids) != len(want) {
		t.Fatalf("list: %d %v", r.status, ids)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Errorf("position %d = %s, want %s", i, ids[i], want[i])
		}
	}
	if list.Rules[2].Destination.Name != nil || *list.Rules[1].Destination.Name != "Two" {
		t.Errorf("names: %+v %+v", list.Rules[2].Destination, list.Rules[1].Destination)
	}
	if !strings.Contains(string(r.raw), `"name":null`) {
		t.Errorf("a deleted destination's name isn't null: %s", r.raw)
	}

	if r := e.do(http.MethodGet, "/v1/rules", uuid.Must(uuid.NewV7()), nil); r.status != http.StatusOK || string(r.raw) != `{"rules":[]}` {
		t.Errorf("empty list: %d %s", r.status, r.raw)
	}

	r = e.do(http.MethodGet, "/v1/rules/"+top.ID.String(), u, nil)
	var got contracts.RuleResponse
	_ = json.Unmarshal(r.raw, &got)
	if r.status != http.StatusOK || !equal(got, top) {
		t.Errorf("get: %d %+v", r.status, got)
	}
	for _, path := range []string{"/v1/rules/" + uuid.NewString(), "/v1/rules/not-an-id"} {
		if r := e.do(http.MethodGet, path, u, nil); r.status != http.StatusNotFound || r.code != "rule_not_found" {
			t.Errorf("%s: %d %s", path, r.status, r.code)
		}
	}
	if r := e.do(http.MethodGet, "/v1/rules/"+top.ID.String(), other, nil); r.status != http.StatusNotFound {
		t.Errorf("another user's rule: %d", r.status)
	}
}

func TestCheckDestination(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	b := e.add(e.benefs, u, "Mum")
	r := e.do(http.MethodGet, "/v1/rules/destination?type=beneficiary&id="+b.String(), u, nil)
	var check contracts.RuleDestinationCheck
	_ = json.Unmarshal(r.raw, &check)
	if r.status != http.StatusOK || !check.CanCreate || check.Rule != nil || check.Destination.Type != contracts.RuleToBeneficiary ||
		check.Destination.ID != b || *check.Destination.Name != "Mum" {
		t.Errorf("free destination: %d %+v", r.status, check)
	}
	for _, q := range []struct{ query, field string }{
		{"type=card&id=" + b.String(), "type"},
		{"type=beneficiary&id=nope", "id"},
		{"type=beneficiary", "id"},
	} {
		if r := e.do(http.MethodGet, "/v1/rules/destination?"+q.query, u, nil); r.status != http.StatusBadRequest || r.fields[q.field] == "" {
			t.Errorf("%s: %d %v", q.query, r.status, r.fields)
		}
	}
}

func TestNeedsSignIn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := uuid.NewString()
	for _, route := range [][2]string{{http.MethodGet, "/v1/rules"}, {http.MethodGet, "/v1/rules/destination"},
		{http.MethodGet, "/v1/rules/" + id}, {http.MethodPost, "/v1/rules"}, {http.MethodPost, "/v1/rules/preview"},
		{http.MethodPatch, "/v1/rules/" + id + "/priority"}, {http.MethodPost, "/v1/rules/" + id + "/activate"},
		{http.MethodPost, "/v1/rules/" + id + "/pause"}, {http.MethodPost, "/v1/rules/" + id + "/resume"},
		{http.MethodDelete, "/v1/rules/" + id}} {
		req := httptest.NewRequestWithContext(t.Context(), route[0], route[1], strings.NewReader(`{"amount":500,"priority":1}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: %d", route[0], route[1], rec.Code)
		}
	}
}

func TestActiveRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	w1, w2, b := e.add(e.wallets, u, "One"), e.add(e.wallets, u, "Two"), e.add(e.benefs, u, "Mum")
	draft, _ := e.create(u, fixed(contracts.RuleToWallet, w1, 100, 1))
	late, _ := e.create(u, fixed(contracts.RuleToWallet, w2, 100, 4))
	first, _ := e.create(u, percent(contracts.RuleToBeneficiary, b, 500, 2))
	e.create(uuid.Must(uuid.NewV7()), fixed(contracts.RuleToWallet, e.add(e.wallets, u, "X"), 100, 1))
	if got, err := e.svc.ActiveRules(t.Context(), u); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("drafts only: %v %v", got, err)
	}
	if _, err := e.pool.Exec(t.Context(), `UPDATE rules.split_rules SET status = 'active' WHERE id = ANY($1)`,
		[]uuid.UUID{late.ID, first.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(t.Context(), `UPDATE rules.split_rules SET status = 'paused' WHERE id = $1`, draft.ID); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.ActiveRules(t.Context(), u)
	if err != nil || len(got) != 2 || got[0].ID != first.ID || got[1].ID != late.ID || got[0].Status != contracts.RuleActive ||
		*got[0].Destination.Name != "Mum" {
		t.Errorf("active: %+v %v", got, err)
	}
}
