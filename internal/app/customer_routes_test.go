package app

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/platform/config"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

var pathParam = regexp.MustCompile(`\{[^}]+\}`)

// servedRoutes returns every registered route with whether its spec
// operation needs a bearer token.
func servedRoutes(t *testing.T) map[string]bool {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	res := httpx.NewResponder(log)
	var served patterns
	register(&served, config.ServerConfig{}, res, nil, mustWire(t, res, log).modules)
	s, _ := loadSpec(t)
	out := map[string]bool{}
	for _, route := range served {
		method, path, _ := strings.Cut(route, " ")
		op, ok := s.Paths[path][strings.ToLower(method)]
		if !ok {
			t.Fatalf("%s is not in the spec", route)
		}
		out[route] = len(op.Security) > 0 && string(op.Security) != "null"
	}
	return out
}

// errorCode sends a request and returns its status and error code.
func (f *flow) errorCode(method, path, token string) (int, string) {
	f.t.Helper()
	req := httptest.NewRequestWithContext(f.t.Context(), method, path, strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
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

// An admin session is refused on every customer route before anything
// runs, so an admin account never gets wallets, rules, verification or a
// salary account of its own.
func TestCustomerRoutesRefuseAdmins(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	admin := f.adminToken("grace.customer-routes@paysplit.test")
	var adminID string
	f.scan(`SELECT id::text FROM auth.users WHERE email = 'grace.customer-routes@paysplit.test'`, nil, &adminID)

	checked := 0
	for route, protected := range servedRoutes(t) {
		method, path, _ := strings.Cut(route, " ")
		if !protected || strings.HasPrefix(path, "/v1/admin/") {
			continue
		}
		checked++
		target := pathParam.ReplaceAllString(path, uuid.NewString())
		if code, errCode := f.errorCode(method, target, admin); code != http.StatusForbidden || errCode != "customer_required" {
			t.Errorf("%s with an admin session: %d %q, want 403 customer_required", route, code, errCode)
		}
	}
	if checked < 50 {
		t.Errorf("only %d customer routes checked", checked)
	}
	for _, table := range []string{"wallet.wallets", "beneficiary.beneficiaries", "rules.split_rules", "kyc.profiles", "salary.accounts"} {
		var n int
		f.scan(`SELECT count(*) FROM `+table+` WHERE user_id = $1`, []any{adminID}, &n)
		if n != 0 {
			t.Errorf("%s has %d rows for the admin", table, n)
		}
	}
	if code, _ := f.errorCode(http.MethodGet, "/v1/admin/me", admin); code != http.StatusOK {
		t.Errorf("admin profile: %d", code)
	}
	tok, _ := f.verifiedUser("ada.customer-routes@example.com")
	if code, _ := f.errorCode(http.MethodGet, "/v1/me", tok); code != http.StatusOK {
		t.Errorf("customer profile: %d", code)
	}
}
