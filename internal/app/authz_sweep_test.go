package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// publicRoutes need no session. Any other route without a bearer token in
// the spec fails TestEveryRouteIsAuthenticated until it is added here on
// purpose.
var publicRoutes = []string{
	"GET /v1/healthz",
	"GET /v1/readyz",
	"POST /v1/auth/signup",
	"POST /v1/auth/verify-email",
	"POST /v1/auth/resend-verification",
	"POST /v1/auth/login",
	"POST /v1/auth/refresh",
	"POST /v1/auth/password/forgot",
	"POST /v1/auth/password/reset",
	"POST /v1/admin/auth/login",
	"POST /v1/admin/auth/refresh",
	"POST /v1/admin/auth/password/forgot",
	"POST /v1/admin/auth/password/reset",
	"POST /v1/webhooks/paystack",
}

// send makes a request with a JSON body and returns its status and error
// code.
func (f *flow) send(method, path, token string, body any) (int, string) {
	f.t.Helper()
	raw, _ := json.Marshal(body)
	if body == nil {
		raw = []byte("{}")
	}
	req := httptest.NewRequestWithContext(f.t.Context(), method, path, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if f.key != "" {
		req.Header.Set(contracts.IdempotencyKeyHeader, f.key)
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	var env struct {
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	if env.Error == nil {
		return rec.Code, ""
	}
	return rec.Code, env.Error.Code
}

func target(path string) string { return pathParam.ReplaceAllString(path, uuid.NewString()) }

// Every route but the listed public ones needs a live session: no token,
// a malformed one and a signed-out one all get 401. The spec says so too.
func TestEveryRouteIsAuthenticated(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	signedOut, _ := f.verifiedUser("ada.signedout@example.com")
	f.must(http.StatusNoContent, http.MethodPost, "/v1/auth/logout", signedOut, nil)
	adminOut := f.adminToken("grace.signedout@paysplit.test")
	f.must(http.StatusNoContent, http.MethodPost, "/v1/admin/auth/logout", adminOut, nil)
	s, _ := loadSpec(t)

	var public []string
	protected := 0
	for route, needsToken := range servedRoutes(t) {
		method, path, _ := strings.Cut(route, " ")
		if !needsToken {
			public = append(public, route)
			continue
		}
		protected++
		op := s.Paths[path][strings.ToLower(method)]
		admin := strings.HasPrefix(path, "/v1/admin/")
		if op.Responses["401"] == nil || op.Responses["403"] == nil {
			t.Errorf("%s: the spec must document 401 and 403", route)
		}
		stale := signedOut
		if admin {
			stale = adminOut
		}
		for _, tt := range []struct{ name, token, code string }{
			{"no token", "", "unauthenticated"},
			{"a malformed token", "not-a-token", "invalid_session"},
			{"a signed-out session", stale, "invalid_session"},
		} {
			if status, code := f.send(method, target(path), tt.token, nil); status != http.StatusUnauthorized || code != tt.code {
				t.Errorf("%s with %s: %d %q, want 401 %s", route, tt.name, status, code, tt.code)
			}
		}
	}
	slices.Sort(public)
	want := slices.Sorted(slices.Values(publicRoutes))
	if !slices.Equal(public, want) {
		t.Errorf("routes without a session:\n got  %q\n want %q", public, want)
	}
	if protected < 65 {
		t.Errorf("only %d protected routes", protected)
	}
}

// A customer session gets 403 admin_required on every admin route, and
// nothing an admin route does happens.
func TestCustomersCannotUseAdminRoutes(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	tok, _ := f.verifiedUser("ada.notadmin@example.com")
	var userID string
	f.scan(`SELECT id::text FROM auth.users WHERE email = 'ada.notadmin@example.com'`, nil, &userID)
	checked := 0
	for route, needsToken := range servedRoutes(t) {
		method, path, _ := strings.Cut(route, " ")
		if !needsToken || !strings.HasPrefix(path, "/v1/admin/") {
			continue
		}
		checked++
		// Aim the user routes at the caller's own account.
		p := strings.ReplaceAll(path, "{id}", userID)
		if !strings.HasPrefix(path, "/v1/admin/users/") {
			p = target(path)
		}
		f.key = uuid.NewString()
		body := map[string]any{"user_id": userID, "amount": 10_000_000, "reason": "testing", "current_password": "correct-horse-battery"}
		if status, code := f.send(method, p, tok, body); status != http.StatusForbidden || code != "admin_required" {
			t.Errorf("%s with a customer session: %d %q, want 403 admin_required", route, status, code)
		}
	}
	f.key = ""
	if checked < 20 {
		t.Errorf("only %d admin routes checked", checked)
	}
	var payins, closed, audited int
	f.scan(`SELECT count(*) FROM payins.payins`, nil, &payins)
	f.scan(`SELECT count(*) FROM auth.users WHERE closed_at IS NOT NULL`, nil, &closed)
	f.scan(`SELECT count(*) FROM audit.audit_logs WHERE action IN ('payin.initiated', 'transfers.reconciled', 'notices.sent',
		'auth.account_closed', 'auth.account_reopened', 'auth.password_changed', 'auth.profile_updated')`, nil, &audited)
	if payins != 0 || closed != 0 || audited != 0 {
		t.Errorf("a refused admin route acted: %d pay-ins, %d closed, %d audited", payins, closed, audited)
	}
}

// One customer can't see or change another's wallets, beneficiaries,
// rules, splits, transactions, receipts or notifications: each is 404, as
// if it didn't exist, and nothing changes. Every customer route with an
// id in its path must be listed.
func TestCustomersCannotReachEachOther(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	ada, customer := f.splitUser("ada.owner@example.com")
	mum := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/beneficiaries", ada, map[string]string{"name": "Mum",
		"category": "family", "bank_code": "044", "account_number": "0123456789"}))
	f.payIn(customer, "T-authz-1", 10_000_000, "")
	f.waitFor(`SELECT count(*) = 1 FROM reporting.transactions WHERE type = 'wallet_allocation'`)
	_, idleCustomer := f.verifiedUser("ada.idle@example.com")
	f.payIn(idleCustomer, "T-authz-2", 5_000_000, "")
	bola, _ := f.verifiedUser("bola.intruder@example.com")

	var wallet, rule, split, txn, note, income string
	f.scan(`SELECT w.id::text FROM wallet.wallets w JOIN auth.users u ON u.id = w.user_id WHERE u.email = 'ada.owner@example.com'`, nil, &wallet)
	f.scan(`SELECT r.id::text FROM rules.split_rules r JOIN auth.users u ON u.id = r.user_id WHERE u.email = 'ada.owner@example.com'`, nil, &rule)
	f.scan(`SELECT id::text FROM splits.runs`, nil, &split)
	f.scan(`SELECT id::text FROM reporting.transactions WHERE type = 'wallet_allocation'`, nil, &txn)
	f.scan(`SELECT n.id::text FROM notify.notifications n JOIN auth.users u ON u.id = n.user_id WHERE u.email = 'ada.owner@example.com' LIMIT 1`, nil, &note)
	f.scan(`SELECT id::text FROM salary.incomes WHERE provider_reference = 'T-authz-2'`, nil, &income)

	attempts := map[string]struct {
		path string
		body any
	}{
		"GET /v1/wallets/{id}":              {"/v1/wallets/" + wallet, nil},
		"PATCH /v1/wallets/{id}":            {"/v1/wallets/" + wallet, map[string]string{"name": "Mine now"}},
		"DELETE /v1/wallets/{id}":           {"/v1/wallets/" + wallet, nil},
		"GET /v1/wallets/{id}/activity":     {"/v1/wallets/" + wallet + "/activity", nil},
		"GET /v1/beneficiaries/{id}":        {"/v1/beneficiaries/" + mum, nil},
		"PATCH /v1/beneficiaries/{id}":      {"/v1/beneficiaries/" + mum, map[string]string{"name": "Mine now"}},
		"DELETE /v1/beneficiaries/{id}":     {"/v1/beneficiaries/" + mum, nil},
		"GET /v1/rules/{id}":                {"/v1/rules/" + rule, nil},
		"DELETE /v1/rules/{id}":             {"/v1/rules/" + rule, nil},
		"PATCH /v1/rules/{id}/priority":     {"/v1/rules/" + rule + "/priority", map[string]int{"priority": 9}},
		"POST /v1/rules/{id}/activate":      {"/v1/rules/" + rule + "/activate", nil},
		"POST /v1/rules/{id}/pause":         {"/v1/rules/" + rule + "/pause", nil},
		"POST /v1/rules/{id}/resume":        {"/v1/rules/" + rule + "/resume", nil},
		"GET /v1/splits/{id}":               {"/v1/splits/" + split, nil},
		"GET /v1/transactions/{id}":         {"/v1/transactions/" + txn, nil},
		"GET /v1/transactions/{id}/receipt": {"/v1/transactions/" + txn + "/receipt", nil},
		"POST /v1/notifications/{id}/read":  {"/v1/notifications/" + note + "/read", nil},
		"GET /v1/rules/destination":         {"/v1/rules/destination?type=wallet&id=" + wallet, nil},
		"POST /v1/rules":                    {"/v1/rules", map[string]any{"name": "Theirs", "destination_type": "beneficiary", "destination_id": mum, "method": "fixed", "amount": 100, "priority": 1}},
		"POST /v1/splits/run-now":           {"/v1/splits/run-now", map[string]any{"income_id": income}},
	}
	for route, needsToken := range servedRoutes(t) {
		_, path, _ := strings.Cut(route, " ")
		if needsToken && strings.Contains(path, "{") && !strings.HasPrefix(path, "/v1/admin/") {
			if _, ok := attempts[route]; !ok {
				t.Errorf("%s takes an id but has no cross-customer case", route)
			}
		}
	}
	for route, a := range attempts {
		method, _, _ := strings.Cut(route, " ")
		f.key = uuid.NewString()
		if status, code := f.send(method, a.path, bola, a.body); status != http.StatusNotFound {
			t.Errorf("%s on another customer's data: %d %q, want 404", route, status, code)
		}
	}
	f.key = ""

	var walletName, ruleStatus string
	var priority int
	var ruleGone, mumGone, read, split2 bool
	f.scan(`SELECT name FROM wallet.wallets WHERE id = $1`, []any{wallet}, &walletName)
	f.scan(`SELECT status, priority, deleted_at IS NOT NULL FROM rules.split_rules WHERE id = $1`, []any{rule}, &ruleStatus, &priority, &ruleGone)
	f.scan(`SELECT deleted_at IS NOT NULL FROM beneficiary.beneficiaries WHERE id = $1`, []any{mum}, &mumGone)
	f.scan(`SELECT read_at IS NOT NULL FROM notify.notifications WHERE id = $1`, []any{note}, &read)
	f.scan(`SELECT split_status = 'split' FROM salary.incomes WHERE id = $1`, []any{income}, &split2)
	if walletName != "Rent" || ruleStatus != "active" || priority != 1 || ruleGone || mumGone || read || split2 {
		t.Errorf("another customer changed things: wallet %q, rule %s/%d deleted %v, beneficiary deleted %v, read %v, split %v",
			walletName, ruleStatus, priority, ruleGone, mumGone, read, split2)
	}

	// Lists show only the caller's own records.
	for _, path := range []string{"/v1/wallets", "/v1/beneficiaries", "/v1/rules", "/v1/splits", "/v1/transactions", "/v1/notifications"} {
		_, data := f.do(http.MethodGet, path, bola, nil)
		for _, theirs := range []string{wallet, mum, rule, split, txn, note} {
			if strings.Contains(string(data), theirs) {
				t.Errorf("GET %s shows another customer's %s", path, theirs)
			}
		}
	}
}
