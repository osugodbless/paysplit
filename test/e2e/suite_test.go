package e2e

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/osugodbless/paysplit/internal/app"
	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/clock"
	"github.com/osugodbless/paysplit/internal/platform/config"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/internal/providers/paystack"
	"github.com/osugodbless/paysplit/migrations"
	"github.com/osugodbless/paysplit/test/fakes"
)

const (
	// webhookSecret signs the suite's webhooks; the app checks them with
	// the real Paystack verifier.
	webhookSecret = "e2e-webhook-secret"
	password      = "correct-horse-battery"
)

// identity approves every claim except for the surname Impostor, which the
// provider's record doesn't match.
type identity struct{}

func (identity) VerifyIdentity(_ context.Context, c contracts.IdentityClaim) (contracts.IdentityMatch, error) {
	return contracts.IdentityMatch{FirstName: true, LastName: c.LastName != "Impostor"}, nil
}

// suite is one scenario's world: the app, its database, the fake provider
// and a clock the scenario can move.
type suite struct {
	t *testing.T
	// ctx outlives the test body, so the closing checks can still run.
	ctx      context.Context
	pool     *pgxpool.Pool
	h        http.Handler
	payments *fakes.PaymentProvider
	clock    *fakes.Clock
	admin    string
	seq      atomic.Int64
}

// newSuite starts the app. setup, if any, configures the fake provider
// before the workers start, so no setting races with them.
func newSuite(t *testing.T, setup ...func(*fakes.PaymentProvider)) *suite {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	s := &suite{t: t, ctx: context.WithoutCancel(t.Context()), pool: pool, payments: fakes.NewPaymentProvider(),
		clock: fakes.NewClock(time.Now().UTC().Truncate(time.Microsecond))}
	for _, f := range setup {
		f(s.payments)
	}
	h, err := app.NewHarness(app.HarnessOptions{Pool: pool, Payments: s.payments, Identity: identity{},
		Webhooks: paystack.NewWebhookVerifier(webhookSecret, clock.System{}), Clock: s.clock,
		KYC: config.KYCConfig{IdentityHashKey: config.Secret(strings.Repeat("e2", 32))}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Start(context.Background()))
	s.h = h.Handler
	// The scheduled reconciliation starts with the app; let it finish.
	s.waitFor(`SELECT count(*) = 1 FROM reconciliation.runs WHERE status <> 'running'`)
	t.Cleanup(s.checkInvariants)
	return s
}

// reply is a response's status, data and error code.
type reply struct {
	status int
	data   json.RawMessage
	code   string
}

func (s *suite) request(method, path, token, key string, body any) reply {
	s.t.Helper()
	raw := []byte("{}")
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			s.t.Fatal(err)
		}
	}
	req := httptest.NewRequestWithContext(s.ctx, method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set(contracts.IdempotencyKeyHeader, key)
	}
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	var env struct {
		Data  json.RawMessage `json:"data"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	r := reply{status: rec.Code, data: env.Data}
	if env.Error != nil {
		r.code = env.Error.Code
	}
	return r
}

// must sends a request that must answer want and decodes its data into out.
func (s *suite) must(want int, method, path, token string, body, out any) {
	s.t.Helper()
	key := ""
	if method == http.MethodPost && (strings.HasPrefix(path, "/v1/splits/run-now") || path == "/v1/admin/payins") {
		key = uuid.NewString()
	}
	r := s.request(method, path, token, key, body)
	if r.status != want {
		s.t.Fatalf("%s %s: %d %s, want %d", method, path, r.status, r.code, want)
	}
	if out != nil {
		if err := json.Unmarshal(r.data, out); err != nil {
			s.t.Fatalf("%s %s: %v", method, path, err)
		}
	}
}

func (s *suite) scan(sql string, args []any, dest ...any) {
	s.t.Helper()
	if err := s.pool.QueryRow(s.ctx, sql, args...).Scan(dest...); err != nil {
		s.t.Fatalf("%s: %v", sql, err)
	}
}

func (s *suite) exec(sql string, args ...any) {
	s.t.Helper()
	if _, err := s.pool.Exec(s.ctx, sql, args...); err != nil {
		s.t.Fatalf("%s: %v", sql, err)
	}
}

func (s *suite) waitFor(sql string, args ...any) {
	s.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		var ok bool
		s.scan(sql, args, &ok)
		if ok {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("timed out waiting for %s %v", sql, args)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// sign is the paystack-signature header for body, as Paystack sends it.
func sign(body []byte) string {
	t := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha512.New, []byte(webhookSecret))
	mac.Write([]byte(t + "."))
	mac.Write(body)
	return "t=" + t + ",v1=e2e:" + hex.EncodeToString(mac.Sum(nil))
}

// webhook delivers a signed Paystack event and returns its status.
func (s *suite) webhook(event string, data map[string]any) int {
	s.t.Helper()
	body, err := json.Marshal(map[string]any{"event": event, "data": data})
	if err != nil {
		s.t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(s.ctx, http.MethodPost, "/v1/webhooks/paystack", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("paystack-signature", sign(body))
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec.Code
}

// customer is a signed-up user and what the suite knows about them.
type customer struct {
	id, token, email, code string
}

// signUp registers a user, verifies their email and signs them in.
func (s *suite) signUp(first, last string) customer {
	s.t.Helper()
	c := customer{email: fmt.Sprintf("%s.%d@example.com", strings.ToLower(first), s.seq.Add(1))}
	s.must(http.StatusAccepted, http.MethodPost, "/v1/auth/signup", "", map[string]string{"first_name": first, "last_name": last,
		"email": c.email, "password": password, "confirm_password": password}, nil)
	s.exec(`UPDATE auth.users SET email_verified_at = now(), phone = '+2348031234567', country = 'NG' WHERE email = $1`, c.email)
	var login struct {
		AccessToken string `json:"access_token"`
	}
	s.must(http.StatusOK, http.MethodPost, "/v1/auth/login", "", map[string]string{"email": c.email, "password": password}, &login)
	c.token = login.AccessToken
	s.scan(`SELECT id::text FROM auth.users WHERE email = $1`, []any{c.email}, &c.id)
	return c
}

// verified is a customer who passed identity verification with the given
// BVN and opened their salary account.
func (s *suite) verified(first, bvn string) customer {
	s.t.Helper()
	c := s.signUp(first, "Lovelace")
	s.must(http.StatusOK, http.MethodPost, "/v1/kyc/identity", c.token, map[string]string{"method": "bvn", "number": bvn}, nil)
	s.must(http.StatusOK, http.MethodPost, "/v1/salary-account", c.token, nil, nil)
	s.scan(`SELECT customer_code FROM salary.accounts WHERE user_id = $1`, []any{c.id}, &c.code)
	return c
}

// adminToken signs in the suite's admin, creating them on first use.
func (s *suite) adminToken() string {
	s.t.Helper()
	if s.admin != "" {
		return s.admin
	}
	a := s.signUp("Grace", "Hopper")
	s.exec(`UPDATE auth.users SET role = 'admin' WHERE id = $1`, a.id)
	var login struct {
		AccessToken string `json:"access_token"`
	}
	s.must(http.StatusOK, http.MethodPost, "/v1/admin/auth/login", "", map[string]string{"email": a.email, "password": password}, &login)
	s.admin = login.AccessToken
	return s.admin
}

func (s *suite) wallet(c customer, name string) string {
	s.t.Helper()
	var w struct {
		ID string `json:"id"`
	}
	s.must(http.StatusCreated, http.MethodPost, "/v1/wallets", c.token, map[string]string{"name": name, "category": "other"}, &w)
	return w.ID
}

func (s *suite) beneficiary(c customer) string {
	s.t.Helper()
	var b struct {
		ID string `json:"id"`
	}
	s.must(http.StatusCreated, http.MethodPost, "/v1/beneficiaries", c.token, map[string]string{"name": "Mum", "category": "family",
		"bank_code": "044", "account_number": "0123456789"}, &b)
	return b.ID
}

// rule makes and activates a rule: amount is kobo for "fixed", basis
// points for "percentage".
func (s *suite) rule(c customer, kind, dest, method string, amount int64, priority int) string {
	s.t.Helper()
	body := map[string]any{"name": "Rule " + strconv.Itoa(priority), "destination_type": kind, "destination_id": dest,
		"method": method, "priority": priority}
	if method == "fixed" {
		body["amount"] = amount
	} else {
		body["basis_points"] = amount
	}
	var r struct {
		ID string `json:"id"`
	}
	s.must(http.StatusCreated, http.MethodPost, "/v1/rules", c.token, body, &r)
	s.must(http.StatusOK, http.MethodPost, "/v1/rules/"+r.ID+"/activate", c.token, nil, nil)
	return r.ID
}

// payIn makes a salary payment Paystack knows about and delivers its
// signed charge.success event, waiting until it is fully handled.
func (s *suite) payIn(c customer, ref string, amount int64) {
	s.t.Helper()
	s.payments.AddPayment(paymentFor(s, c, ref, amount))
	if status := s.webhook("charge.success", map[string]any{"reference": ref, "amount": amount}); status != http.StatusOK {
		s.t.Fatalf("charge.success %s: %d", ref, status)
	}
	s.settled(ref)
}

// settled waits until every event about ref has been handled.
func (s *suite) settled(ref string) {
	s.t.Helper()
	s.waitFor(`SELECT count(*) > 0 AND count(*) FILTER (WHERE status = 'pending') = 0
		FROM webhooks.events WHERE payload->'data'->>'reference' = $1`, ref)
}

// balance is a ledger account's balance through the API owner's view.
func (s *suite) balance(c customer, path string) int64 {
	s.t.Helper()
	var b struct {
		Balance int64 `json:"balance"`
	}
	s.must(http.StatusOK, http.MethodGet, path, c.token, nil, &b)
	return b.Balance
}

// checkInvariants runs after every scenario: the ledger balances, no
// customer is overdrawn, each income has at most one split and each item
// at most one live transfer, and a reconciliation run finds nothing.
func (s *suite) checkInvariants() {
	t := s.t
	if t.Failed() {
		return
	}
	var n int
	s.scan(`SELECT count(*) FROM (SELECT journal_id FROM ledger.entries GROUP BY journal_id HAVING sum(amount) <> 0) x`, nil, &n)
	if n != 0 {
		t.Errorf("%d unbalanced journals", n)
	}
	s.scan(`SELECT count(*) FROM ledger.accounts WHERE NOT allow_negative AND balance < 0`, nil, &n)
	if n != 0 {
		t.Errorf("%d overdrawn accounts", n)
	}
	s.scan(`SELECT count(*) FROM (SELECT income_id FROM splits.runs GROUP BY income_id HAVING count(*) > 1) x`, nil, &n)
	if n != 0 {
		t.Errorf("%d incomes split twice", n)
	}
	s.scan(`SELECT count(*) FROM (SELECT item_id FROM transfers.transfers
		WHERE status IN ('queued', 'sending', 'submitted', 'unknown') GROUP BY item_id HAVING count(*) > 1) x`, nil, &n)
	if n != 0 {
		t.Errorf("%d split items with two live transfers", n)
	}
	var r struct {
		Status string `json:"status"`
		Found  int    `json:"found"`
		Error  string `json:"error"`
	}
	s.must(http.StatusCreated, http.MethodPost, "/v1/admin/reconciliation/run", s.adminToken(), nil, &r)
	if r.Status != "clean" {
		var o json.RawMessage
		s.must(http.StatusOK, http.MethodGet, "/v1/admin/reconciliation", s.adminToken(), nil, &o)
		t.Errorf("reconciliation %s (%d found, %q): %s", r.Status, r.Found, r.Error, o)
	}
}

func paymentFor(s *suite, c customer, ref string, amount int64) contracts.Transaction {
	at := s.clock.Now()
	return contracts.Transaction{Reference: ref, ProviderID: 4099260516, Status: "success", Amount: amount, Currency: "NGN",
		Channel: "dedicated_nuban", CustomerCode: c.code, PaidAt: &at}
}

// submittedTransfer waits for the one beneficiary transfer to reach the
// provider and returns its reference.
func (s *suite) submittedTransfer() string {
	s.t.Helper()
	s.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'submitted'`)
	var ref string
	s.scan(`SELECT reference FROM transfers.transfers WHERE status = 'submitted'`, nil, &ref)
	return ref
}
