package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

var start = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// customers keeps customers newest first and searches their emails.
type customers struct {
	list   []contracts.Customer
	closed int
	err    error
}

func (c *customers) SearchCustomers(_ context.Context, q contracts.CustomerQuery) ([]contracts.Customer, error) {
	if c.err != nil {
		return nil, c.err
	}
	var out []contracts.Customer
	for _, u := range c.list {
		if q.Before != nil && u.ID.String() >= q.Before.String() || !strings.Contains(u.Email, q.Search) {
			continue
		}
		if len(out) == q.Limit {
			break
		}
		out = append(out, u)
	}
	return out, nil
}

func (c *customers) Customer(_ context.Context, id uuid.UUID) (contracts.Customer, error) {
	for _, u := range c.list {
		if u.ID == id {
			return u, nil
		}
	}
	return contracts.Customer{}, contracts.ErrUserNotFound
}

func (c *customers) CustomersByID(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]contracts.Customer, error) {
	out := map[uuid.UUID]contracts.Customer{}
	for _, u := range c.list {
		if slices.Contains(ids, u.ID) {
			out[u.ID] = u
		}
	}
	return out, c.err
}

func (c *customers) CountCustomers(context.Context) (contracts.CustomerCounts, error) {
	return contracts.CustomerCounts{Registered: len(c.list), Closed: c.closed}, c.err
}

// kyc approves the users in approved.
type kyc struct{ approved map[uuid.UUID]bool }

func (k kyc) Eligibilities(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]contracts.EligibilityStatus, error) {
	out := map[uuid.UUID]contracts.EligibilityStatus{}
	for _, id := range ids {
		out[id] = contracts.EligibilityStatus{Status: contracts.KYCNotStarted}
		if k.approved[id] {
			out[id] = contracts.EligibilityStatus{Status: contracts.KYCApproved, Tier: 1, CanUseFinancialActions: true,
				PerTransactionLimit: 100_000_000, DailyLimit: 500_000_000}
		}
	}
	return out, nil
}

func (k kyc) CountApproved(context.Context) (int, error) { return len(k.approved), nil }

type salaries struct{ totals contracts.SalaryTotals }

func (salaries) AccountStatuses(context.Context, []uuid.UUID) (map[uuid.UUID]contracts.SalaryAccountStatus, error) {
	return nil, errors.New("not used")
}

func (s salaries) Received(context.Context) (contracts.SalaryTotals, error) { return s.totals, nil }

type accounts struct{ kyc kyc }

func (a accounts) Account(_ context.Context, id uuid.UUID) (contracts.SalaryAccountResponse, error) {
	if a.kyc.approved[id] {
		number := "1238602319"
		return contracts.SalaryAccountResponse{Status: contracts.SalaryAccountActive, AccountNumber: &number, Balance: 50_000}, nil
	}
	return contracts.SalaryAccountResponse{Status: contracts.SalaryAccountNotStarted}, nil
}

func (accounts) IncomeByReference(context.Context, string) (*contracts.SalaryIncome, error) {
	return nil, nil
}

// payins remembers every batch it is asked for.
type payins struct {
	kyc     kyc
	batches [][]uuid.UUID
}

func (p *payins) PayinChecks(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]contracts.PayinCheck, error) {
	p.batches = append(p.batches, ids)
	out := map[uuid.UUID]contracts.PayinCheck{}
	for _, id := range ids {
		if p.kyc.approved[id] {
			out[id] = contracts.PayinCheck{KYCStatus: contracts.KYCApproved, SalaryAccountStatus: contracts.SalaryAccountActive, Eligible: true}
			continue
		}
		out[id] = contracts.PayinCheck{KYCStatus: contracts.KYCNotStarted, SalaryAccountStatus: contracts.SalaryAccountNotStarted,
			Block: &contracts.PayinBlock{Code: "payin_kyc_required", Message: "this user hasn't passed identity verification"}}
	}
	return out, nil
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
	t         *testing.T
	customers *customers
	kyc       kyc
	payins    *payins
	incomes   *incomes
	runs      *runs
	config    *configuration
	mux       *http.ServeMux
	admin     string
}

// newEnv has n customers, newest first; the even ones are verified with
// an active salary account.
func newEnv(t *testing.T, n int) *env {
	t.Helper()
	e := &env{t: t, customers: &customers{closed: 1}, kyc: kyc{approved: map[uuid.UUID]bool{}},
		admin: "Bearer admin:" + uuid.Must(uuid.NewV7()).String()}
	for i := range n {
		id := uuid.Must(uuid.NewV7())
		c := contracts.Customer{ID: id, FirstName: "Ada", LastName: "Lovelace", Email: id.String() + "@example.com",
			CreatedAt: start.Add(time.Duration(i) * time.Minute)}
		if i%2 == 0 {
			e.kyc.approved[id] = true
			c.Phone, c.Country, c.SalaryDay, c.EmailVerified = "+234******4567", "NG", 25, true
		}
		if i == 1 {
			closed := start
			c.ClosedAt = &closed
		}
		e.customers.list = append([]contracts.Customer{c}, e.customers.list...)
	}
	e.payins = &payins{kyc: e.kyc}
	e.incomes, e.runs = &incomes{}, &runs{byIncome: map[uuid.UUID]contracts.SplitRunResponse{}}
	e.config = &configuration{}
	m := New(Deps{Customers: e.customers, KYC: e.kyc, Salaries: salaries{contracts.SalaryTotals{Amount: 700_100, Payments: 2}},
		Accounts: accounts{e.kyc}, Payins: e.payins, Incomes: e.incomes, Runs: e.runs,
		Wallets: e.config, Payees: e.config, Rules: e.config, Verifier: verifier{},
		Responder: httpx.NewResponder(slog.New(slog.NewTextHandler(io.Discard, nil)))})
	e.mux = http.NewServeMux()
	m.RegisterRoutes(e.mux)
	return e
}

func (e *env) get(path, auth string, into any) (int, string) {
	e.t.Helper()
	req := httptest.NewRequestWithContext(e.t.Context(), http.MethodGet, path, nil)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	var body struct {
		Data  json.RawMessage `json:"data"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		e.t.Fatalf("%s: %v %s", path, err, rec.Body)
	}
	if body.Error != nil {
		return rec.Code, body.Error.Code
	}
	if into != nil {
		if err := json.Unmarshal(body.Data, into); err != nil {
			e.t.Fatal(err)
		}
	}
	return rec.Code, ""
}

func TestStats(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 5)
	var got contracts.AdminStatsResponse
	if code, _ := e.get("/v1/admin/stats", e.admin, &got); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	want := contracts.AdminStatsResponse{RegisteredUsers: 5, VerifiedUsers: 3, UnverifiedUsers: 2, ClosedUsers: 1,
		SalaryPaid: 700_100, SalaryPayments: 2}
	if got != want {
		t.Errorf("stats %+v, want %+v", got, want)
	}
	// Unverified never goes below zero, even if verification counts run ahead.
	e.customers.list = nil
	if _, _ = e.get("/v1/admin/stats", e.admin, &got); got.UnverifiedUsers != 0 {
		t.Errorf("unverified %d", got.UnverifiedUsers)
	}
}

func TestListUsers(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 5)
	var page contracts.AdminUserListResponse
	var seen []uuid.UUID
	path := "/v1/admin/users?limit=2"
	for pages := 0; ; pages++ {
		if pages > 3 {
			t.Fatal("paging never ends")
		}
		if code, _ := e.get(path, e.admin, &page); code != http.StatusOK {
			t.Fatalf("%s: %d", path, code)
		}
		if len(page.Users) > 2 {
			t.Fatalf("page of %d", len(page.Users))
		}
		for _, u := range page.Users {
			seen = append(seen, u.ID)
			if u.Verified != e.kyc.approved[u.ID] || u.Payin.Eligible != e.kyc.approved[u.ID] ||
				(u.Payin.Block == nil) != e.kyc.approved[u.ID] {
				t.Errorf("%v: %+v", u.ID, u)
			}
		}
		if page.NextBefore == nil {
			break
		}
		path = "/v1/admin/users?limit=2&before=" + page.NextBefore.String()
	}
	var want []uuid.UUID
	for _, c := range e.customers.list {
		want = append(want, c.ID)
	}
	if !slices.Equal(seen, want) {
		t.Errorf("paged %v, want %v", seen, want)
	}
	// Each page asks for pay-in checks once, for that page only.
	for _, b := range e.payins.batches {
		if len(b) > 2 {
			t.Errorf("a batch of %d", len(b))
		}
	}

	// A page that ends exactly on the last customer has no next page.
	if _, _ = e.get("/v1/admin/users?limit=5", e.admin, &page); len(page.Users) != 5 || page.NextBefore != nil {
		t.Errorf("full page: %d users, next %v", len(page.Users), page.NextBefore)
	}
	target := e.customers.list[3]
	if _, _ = e.get("/v1/admin/users?search="+target.ID.String()[:30], e.admin, &page); len(page.Users) != 1 ||
		page.Users[0].ID != target.ID || !page.Users[0].Closed {
		t.Errorf("search: %+v", page.Users)
	}
	if _, _ = e.get("/v1/admin/users?search=nobody", e.admin, &page); page.Users == nil || len(page.Users) != 0 {
		t.Errorf("no match: %#v", page.Users)
	}
}

func TestGetUser(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	verified, plain := e.customers.list[1], e.customers.list[0]
	var got contracts.AdminUserDetail
	if code, _ := e.get("/v1/admin/users/"+verified.ID.String(), e.admin, &got); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if got.Phone == nil || *got.Phone != "+234******4567" || *got.Country != "NG" || *got.SalaryDay != 25 || !got.EmailVerified ||
		got.Verification.Status != contracts.KYCApproved || got.Verification.DailyLimit != 500_000_000 ||
		got.SalaryAccount.Status != contracts.SalaryAccountActive || !got.Payin.Eligible || got.ClosedAt != nil {
		t.Errorf("verified customer: %+v", got)
	}
	got = contracts.AdminUserDetail{}
	e.get("/v1/admin/users/"+plain.ID.String(), e.admin, &got)
	if got.Phone != nil || got.Country != nil || got.SalaryDay != nil || got.Payin.Eligible || got.Payin.Block == nil ||
		got.ClosedAt == nil {
		t.Errorf("plain customer: %+v", got)
	}
}

func TestAdminUserRefusals(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 1)
	user := "Bearer " + uuid.Must(uuid.NewV7()).String()
	for _, tt := range []struct {
		path, auth string
		status     int
		code       string
	}{
		{"/v1/admin/stats", "", http.StatusUnauthorized, "unauthenticated"},
		{"/v1/admin/stats", user, http.StatusForbidden, "admin_required"},
		{"/v1/admin/users", user, http.StatusForbidden, "admin_required"},
		{"/v1/admin/users/" + e.customers.list[0].ID.String(), user, http.StatusForbidden, "admin_required"},
		{"/v1/admin/users/not-a-uuid", e.admin, http.StatusNotFound, "user_not_found"},
		{"/v1/admin/users/" + uuid.Must(uuid.NewV7()).String(), e.admin, http.StatusNotFound, "user_not_found"},
		{"/v1/admin/users?limit=0", e.admin, http.StatusBadRequest, "invalid_input"},
		{"/v1/admin/users?limit=101", e.admin, http.StatusBadRequest, "invalid_input"},
		{"/v1/admin/users?limit=ten", e.admin, http.StatusBadRequest, "invalid_input"},
		{"/v1/admin/users?before=yesterday", e.admin, http.StatusBadRequest, "invalid_input"},
		{"/v1/admin/users?search=%20%20", e.admin, http.StatusBadRequest, "invalid_input"},
		{"/v1/admin/users?search=" + strings.Repeat("é", maxSearch+1), e.admin, http.StatusBadRequest, "invalid_input"},
	} {
		if status, code := e.get(tt.path, tt.auth, nil); status != tt.status || code != tt.code {
			t.Errorf("%s: %d %q, want %d %q", tt.path, status, code, tt.status, tt.code)
		}
	}
	e.customers.err = errors.New("database down")
	if status, code := e.get("/v1/admin/users", e.admin, nil); status != http.StatusInternalServerError || code != "internal_error" {
		t.Errorf("a failing lookup: %d %q", status, code)
	}
}
