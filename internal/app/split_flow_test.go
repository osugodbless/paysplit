package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/clock"
	"github.com/osugodbless/paysplit/internal/platform/config"
	"github.com/osugodbless/paysplit/internal/platform/crypto"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/migrations"
	"github.com/osugodbless/paysplit/test/fakes"
)

// anySignature accepts every webhook: the signature check has its own tests.
type anySignature struct{}

func (anySignature) Verify([]byte, string) error { return nil }

// flow is the whole app on a test database, with a fake payment provider
// and its background workers running.
type flow struct {
	t        *testing.T
	pool     *pgxpool.Pool
	h        http.Handler
	payments *fakes.PaymentProvider
	// key, when set, is sent as the Idempotency-Key.
	key string
}

func newFlow(t *testing.T) *flow {
	t.Helper()
	return newFlowWith(t, nil, config.KYCConfig{})
}

// newFlowWith is newFlow with an identity provider for verification.
func newFlowWith(t *testing.T, identity contracts.VerificationProvider, kycCfg config.KYCConfig) *flow {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	res := httpx.NewResponder(log)
	hasher, err := crypto.NewPasswordHasher(4)
	if err != nil {
		t.Fatal(err)
	}
	payments := fakes.NewPaymentProvider()
	w, err := wire(config.MailConfig{}, kycCfg, payments, identity, anySignature{}, pool, res, log, hasher, clock.System{})
	if err != nil {
		t.Fatal(err)
	}
	h, err := routes(config.ServerConfig{}, log, res, nil, w.modules...)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for _, run := range w.workers {
		wg.Go(func() { _ = run(ctx) })
	}
	t.Cleanup(func() { cancel(); wg.Wait() })
	return &flow{t: t, pool: pool, h: h, payments: payments}
}

func (f *flow) do(method, path, token string, body any) (int, json.RawMessage) {
	f.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			f.t.Fatal(err)
		}
	}
	req := httptest.NewRequestWithContext(f.t.Context(), method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("paystack-signature", "t=1,v1=k:00")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if f.key != "" {
		req.Header.Set(contracts.IdempotencyKeyHeader, f.key)
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	return rec.Code, env.Data
}

func (f *flow) must(want int, method, path, token string, body any) json.RawMessage {
	f.t.Helper()
	code, data := f.do(method, path, token, body)
	if code != want {
		f.t.Fatalf("%s %s: %d, want %d: %s", method, path, code, want, data)
	}
	return data
}

func (f *flow) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.t.Context(), sql, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *flow) scan(sql string, args []any, dest ...any) {
	f.t.Helper()
	if err := f.pool.QueryRow(f.t.Context(), sql, args...).Scan(dest...); err != nil {
		f.t.Fatal(err)
	}
}

func id(t *testing.T, data json.RawMessage) string {
	t.Helper()
	var v struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &v); err != nil || v.ID == "" {
		t.Fatalf("no id in %s", data)
	}
	return v.ID
}

// verifiedUser signs a user up, approves their identity and opens their
// salary account. It returns their token and provider customer code.
func (f *flow) verifiedUser(email string) (string, string) {
	f.t.Helper()
	f.must(http.StatusAccepted, http.MethodPost, "/v1/auth/signup", "", map[string]string{"first_name": "Ada", "last_name": "Lovelace",
		"email": email, "password": "correct-horse-battery", "confirm_password": "correct-horse-battery"})
	f.exec(`UPDATE auth.users SET email_verified_at = now(), phone = '+2348031234567', country = 'NG' WHERE email = $1`, email)
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodPost, "/v1/auth/login", "",
		map[string]string{"email": email, "password": "correct-horse-battery"}), &tok)
	f.exec(`INSERT INTO kyc.profiles (user_id, status, method, identifier_last4, identity_verified_at, approved_at, created_at, updated_at)
		SELECT id, 'approved', 'bvn', '1234', now(), now(), now(), now() FROM auth.users WHERE email = $1`, email)
	f.must(http.StatusOK, http.MethodPost, "/v1/salary-account", tok.AccessToken, nil)
	var code string
	f.scan(`SELECT a.customer_code FROM salary.accounts a JOIN auth.users u ON u.id = a.user_id WHERE u.email = $1`, []any{email}, &code)
	return tok.AccessToken, code
}

// payIn delivers a confirmed salary payment by webhook, as the provider
// would, and waits until the worker has recorded the income and finished
// the event, which includes the automatic split of the new income.
func (f *flow) payIn(customer, ref string, amount int64, extra string) {
	f.t.Helper()
	at := time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)
	f.payments.AddPayment(contracts.Transaction{Reference: ref, ProviderID: 4099260516, Status: "success", Amount: amount,
		Currency: "NGN", Channel: "dedicated_nuban", CustomerCode: customer, PaidAt: &at})
	f.must(http.StatusOK, http.MethodPost, "/v1/webhooks/paystack", "",
		map[string]any{"event": "charge.success", "data": map[string]any{"reference": ref, "amount": amount, "note": extra}})
	f.waitFor(`SELECT count(*) = 1 FROM salary.incomes WHERE provider_reference = $1`, ref)
	f.waitFor(`SELECT count(*) > 0 AND count(*) FILTER (WHERE status = 'pending') = 0
		FROM webhooks.events WHERE payload->'data'->>'reference' = $1`, ref)
}

func (f *flow) waitFor(sql string, args ...any) {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var ok bool
		f.scan(sql, args, &ok)
		if ok {
			return
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("timed out waiting for %s", sql)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (f *flow) balance(token, path string) int64 {
	f.t.Helper()
	var v struct {
		Balance int64 `json:"balance"`
	}
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, path, token, nil), &v)
	return v.Balance
}

// A salary pay-in is split by the user's active rules as it arrives, on the
// real ledger: wallets are paid, the beneficiary's share is held, the rest
// stays in the salary account, and repeat deliveries change nothing.
func TestPayinIsSplit(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	tok, customer := f.verifiedUser("ada.split@example.com")

	rent := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/wallets", tok, map[string]string{"name": "Rent", "category": "rent"}))
	fun := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/wallets", tok, map[string]string{"name": "Fun", "category": "other"}))
	mum := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/beneficiaries", tok, map[string]string{"name": "Mum",
		"category": "family", "bank_code": "044", "account_number": "0123456789"}))
	rule := func(name, kind, dest, method string, v int64, priority int) {
		body := map[string]any{"name": name, "destination_type": kind, "destination_id": dest, "method": method, "priority": priority}
		if method == "fixed" {
			body["amount"] = v
		} else {
			body["basis_points"] = v
		}
		r := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, body))
		f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+r+"/activate", tok, nil)
	}
	rule("Mum", "beneficiary", mum, "percentage", 1000, 1)
	rule("Rent", "wallet", rent, "fixed", 30_000_000, 2)
	rule("Fun", "wallet", fun, "fixed", 20_000_000, 3)

	// ₦500,000.01: Mum's 10% rounds down to ₦50,000.00, Rent takes
	// ₦300,000.00, and Fun's ₦200,000.00 doesn't fit in what is left.
	f.payIn(customer, "T-flow-1", 50_000_001, "")
	f.waitFor(`SELECT count(*) = 1 FROM splits.runs`)
	// The same payment again, and under another event: no second split.
	f.must(http.StatusOK, http.MethodPost, "/v1/webhooks/paystack", "",
		map[string]any{"event": "charge.success", "data": map[string]any{"reference": "T-flow-1", "amount": 50_000_001, "note": ""}})
	f.payIn(customer, "T-flow-1", 50_000_001, "redelivered")

	var status string
	var toWallets, toBeneficiaries, remainder int64
	f.scan(`SELECT status, to_wallets, to_beneficiaries, remainder FROM splits.runs`, nil, &status, &toWallets, &toBeneficiaries, &remainder)
	if status != "pending" || toWallets != 30_000_000 || toBeneficiaries != 5_000_000 || remainder != 15_000_001 {
		t.Errorf("run %s: wallets %d, beneficiaries %d, remainder %d", status, toWallets, toBeneficiaries, remainder)
	}
	if got := f.balance(tok, "/v1/salary-account"); got != 15_000_001 {
		t.Errorf("salary balance %d", got)
	}
	if got := f.balance(tok, "/v1/wallets/"+rent); got != 30_000_000 {
		t.Errorf("rent balance %d", got)
	}
	if got := f.balance(tok, "/v1/wallets/"+fun); got != 0 {
		t.Errorf("fun balance %d", got)
	}
	var held int64
	f.scan(`SELECT a.balance FROM ledger.accounts a JOIN splits.payout_holds h ON h.ledger_account_id = a.id`, nil, &held)
	if held != 5_000_000 {
		t.Errorf("held for transfers %d", held)
	}

	// Mum's share is sent once, from the held money, to her recipient; it
	// stays held until the provider reports the outcome.
	f.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'submitted'`)
	var recipient string
	f.scan(`SELECT recipient_code FROM beneficiary.beneficiaries WHERE id = $1`, []any{mum}, &recipient)
	sent := f.payments.Transfers()
	if len(sent) != 1 || sent[0].Amount != 5_000_000 || sent[0].RecipientCode != recipient || recipient == "" {
		t.Errorf("transfers sent %+v", sent)
	}
	var unbalanced, runs, incomes int
	f.scan(`SELECT count(*) FROM (SELECT journal_id FROM ledger.entries GROUP BY journal_id HAVING sum(amount) <> 0) j`, nil, &unbalanced)
	f.scan(`SELECT count(*) FROM splits.runs`, nil, &runs)
	f.scan(`SELECT count(*) FROM salary.incomes WHERE split_status = 'split'`, nil, &incomes)
	if unbalanced != 0 || runs != 1 || incomes != 1 {
		t.Errorf("%d unbalanced journals, %d runs, %d split incomes", unbalanced, runs, incomes)
	}

	// The paid wallet still can't be deleted while its rule is active.
	if code, _ := f.do(http.MethodDelete, "/v1/wallets/"+rent, tok, nil); code != http.StatusUnprocessableEntity {
		t.Errorf("delete a funded wallet with an active rule: %d", code)
	}
}

// With no active rule when the money arrives, the income is kept, whole and
// unsplit.
func TestPayinWithoutActiveRulesStaysUnsplit(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	tok, customer := f.verifiedUser("grace.unsplit@example.com")
	f.payIn(customer, "T-flow-2", 1_000_000, "")
	var split string
	f.scan(`SELECT split_status FROM salary.incomes`, nil, &split)
	var runs int
	f.scan(`SELECT count(*) FROM splits.runs`, nil, &runs)
	if split != "unsplit" || runs != 0 {
		t.Errorf("income %s, %d runs", split, runs)
	}
	if got := f.balance(tok, "/v1/salary-account"); got != 1_000_000 {
		t.Errorf("salary balance %d", got)
	}
}

// A transfer the provider refuses returns the beneficiary's share to the
// salary account, and the run shows the payout failed.
func TestRejectedPayoutReturnsToSalary(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	f.payments.Fail = func(op string) error {
		if op == "InitiateTransfer" {
			return contracts.ErrTransferRejected
		}
		return nil
	}
	tok, customer := f.verifiedUser("katherine.rejected@example.com")
	rent := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/wallets", tok, map[string]string{"name": "Rent", "category": "rent"}))
	mum := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/beneficiaries", tok, map[string]string{"name": "Mum",
		"category": "family", "bank_code": "044", "account_number": "0123456789"}))
	for _, body := range []map[string]any{
		{"name": "Mum", "destination_type": "beneficiary", "destination_id": mum, "method": "fixed", "amount": 2_000_000, "priority": 1},
		{"name": "Rent", "destination_type": "wallet", "destination_id": rent, "method": "fixed", "amount": 3_000_000, "priority": 2},
	} {
		r := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, body))
		f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+r+"/activate", tok, nil)
	}

	f.payIn(customer, "T-flow-3", 10_000_000, "")
	f.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'failed' AND failure_reason = 'rejected'`)

	var status string
	var toBeneficiaries, remainder int64
	f.scan(`SELECT status, to_beneficiaries, remainder FROM splits.runs`, nil, &status, &toBeneficiaries, &remainder)
	if status != "partially_completed" || toBeneficiaries != 0 || remainder != 7_000_000 {
		t.Errorf("run %s: beneficiaries %d, remainder %d", status, toBeneficiaries, remainder)
	}
	var item, reason string
	f.scan(`SELECT status, failure_reason FROM splits.run_items WHERE destination_type = 'beneficiary'`, nil, &item, &reason)
	if item != "failed" || reason != "rejected" {
		t.Errorf("item %s, %s", item, reason)
	}
	if got := f.balance(tok, "/v1/salary-account"); got != 7_000_000 {
		t.Errorf("salary balance %d", got)
	}
	var held int64
	var unbalanced int
	f.scan(`SELECT a.balance FROM ledger.accounts a JOIN splits.payout_holds h ON h.ledger_account_id = a.id`, nil, &held)
	f.scan(`SELECT count(*) FROM (SELECT journal_id FROM ledger.entries GROUP BY journal_id HAVING sum(amount) <> 0) j`, nil, &unbalanced)
	if held != 0 || unbalanced != 0 {
		t.Errorf("held %d, %d unbalanced journals", held, unbalanced)
	}
}

// Paystack's outcome events settle a sent payout on the ledger: paid, it
// leaves the hold for the external payout account; reversed, it comes back
// to the salary account. Repeat and late events change nothing.
func TestTransferOutcomesSettleTheLedger(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	tok, customer := f.verifiedUser("dorothy.outcomes@example.com")
	mum := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/beneficiaries", tok, map[string]string{"name": "Mum",
		"category": "family", "bank_code": "044", "account_number": "0123456789"}))
	r := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, map[string]any{"name": "Mum",
		"destination_type": "beneficiary", "destination_id": mum, "method": "fixed", "amount": 2_000_000, "priority": 1}))
	f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+r+"/activate", tok, nil)
	f.payIn(customer, "T-flow-4", 10_000_000, "")
	f.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'submitted'`)
	var ref string
	f.scan(`SELECT reference FROM transfers.transfers`, nil, &ref)

	deliver := func(event, status string) {
		f.payments.SetTransferStatus(ref, status)
		f.must(http.StatusOK, http.MethodPost, "/v1/webhooks/paystack", "",
			map[string]any{"event": event, "data": map[string]any{"reference": ref, "status": status, "amount": 2_000_000}})
	}
	balances := func() (held, paidOut, salary int64) {
		f.scan(`SELECT a.balance FROM ledger.accounts a JOIN splits.payout_holds h ON h.ledger_account_id = a.id`, nil, &held)
		f.scan(`SELECT balance FROM ledger.accounts WHERE kind = 'external_payout' AND owner_id IS NULL`, nil, &paidOut)
		return held, paidOut, f.balance(tok, "/v1/salary-account")
	}

	deliver("transfer.success", "success")
	f.waitFor(`SELECT status = 'successful' FROM transfers.transfers`)
	deliver("transfer.success", "success")
	f.waitFor(`SELECT count(*) = 0 FROM webhooks.events WHERE status = 'pending'`)
	if held, paidOut, salary := balances(); held != 0 || paidOut != 2_000_000 || salary != 8_000_000 {
		t.Errorf("after success: held %d, paid out %d, salary %d", held, paidOut, salary)
	}
	var run string
	f.scan(`SELECT status FROM splits.runs`, nil, &run)
	if run != "successful" {
		t.Errorf("run %s after success", run)
	}

	deliver("transfer.reversed", "reversed")
	f.waitFor(`SELECT status = 'reversed' FROM transfers.transfers`)
	// The success event again, late: the transfer stays reversed.
	deliver("transfer.success", "reversed")
	f.waitFor(`SELECT count(*) = 0 FROM webhooks.events WHERE status = 'pending'`)
	if held, paidOut, salary := balances(); held != 0 || paidOut != 0 || salary != 10_000_000 {
		t.Errorf("after reversal: held %d, paid out %d, salary %d", held, paidOut, salary)
	}
	var item, reason string
	var unbalanced int
	f.scan(`SELECT r.status, i.status, i.failure_reason FROM splits.runs r JOIN splits.run_items i ON i.run_id = r.id`, nil, &run, &item, &reason)
	f.scan(`SELECT count(*) FROM (SELECT journal_id FROM ledger.entries GROUP BY journal_id HAVING sum(amount) <> 0) j`, nil, &unbalanced)
	if run != "failed" || item != "failed" || reason != "reversed" || unbalanced != 0 {
		t.Errorf("run %s, item %s (%s), %d unbalanced journals", run, item, reason, unbalanced)
	}

	// Every event was delivered at least twice; each notice and its email
	// exist once.
	deliver("transfer.reversed", "reversed")
	f.waitFor(`SELECT count(*) = 0 FROM webhooks.events WHERE status = 'pending'`)
	var notices string
	f.scan(`SELECT string_agg(n.type || ':' || n.title, ', ' ORDER BY n.created_at, n.type)
		FROM notify.notifications n JOIN notify.email_outbox o ON o.notification_id = n.id
		WHERE n.type IN ('split_executed', 'split_insufficient_funds', 'disbursement_receipt', 'transfer_failed', 'transfer_retrying')`,
		nil, &notices)
	if want := "split_executed:Your salary was split, disbursement_receipt:Transfer sent, transfer_failed:Transfer failed"; notices != want {
		t.Errorf("notices %q, want %q", notices, want)
	}
}

// A payout whose answer was lost is checked with the provider on an
// admin's request and settled, never sent twice; other users can't ask.
func TestAdminReconcilesALostTransfer(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	f.payments.LoseTransferAnswers = true
	tok, customer := f.verifiedUser("mary.reconcile@example.com")
	mum := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/beneficiaries", tok, map[string]string{"name": "Mum",
		"category": "family", "bank_code": "044", "account_number": "0123456789"}))
	r := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, map[string]any{"name": "Mum",
		"destination_type": "beneficiary", "destination_id": mum, "method": "fixed", "amount": 2_000_000, "priority": 1}))
	f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+r+"/activate", tok, nil)
	f.payIn(customer, "T-flow-5", 10_000_000, "")
	f.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'unknown'`)

	if code, _ := f.do(http.MethodPost, "/v1/admin/transfers/reconcile", tok, nil); code != http.StatusForbidden {
		t.Errorf("a user reconciled: %d", code)
	}
	f.must(http.StatusAccepted, http.MethodPost, "/v1/auth/signup", "", map[string]string{"first_name": "Ada", "last_name": "Admin",
		"email": "ada.admin@example.com", "password": "correct-horse-battery", "confirm_password": "correct-horse-battery"})
	f.exec(`UPDATE auth.users SET email_verified_at = now(), role = 'admin' WHERE email = 'ada.admin@example.com'`)
	var login struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodPost, "/v1/admin/auth/login", "",
		map[string]string{"email": "ada.admin@example.com", "password": "correct-horse-battery"}), &login)

	var ref string
	f.scan(`SELECT reference FROM transfers.transfers`, nil, &ref)
	f.payments.SetTransferStatus(ref, "success")
	f.exec(`UPDATE transfers.transfers SET next_check_at = now() - interval '1 second'`)
	var out contracts.ReconcileResponse
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodPost, "/v1/admin/transfers/reconcile", login.AccessToken, nil), &out)
	if out.Checked != 1 || out.Settled != 1 || out.Mismatches == nil {
		t.Errorf("reconcile %+v", out)
	}
	var status string
	var held, audits int64
	f.scan(`SELECT status FROM transfers.transfers`, nil, &status)
	f.scan(`SELECT a.balance FROM ledger.accounts a JOIN splits.payout_holds h ON h.ledger_account_id = a.id`, nil, &held)
	f.scan(`SELECT count(*) FROM audit.audit_logs WHERE action = 'transfers.reconciled'`, nil, &audits)
	if status != "successful" || held != 0 || len(f.payments.Transfers()) != 1 || audits != 1 {
		t.Errorf("transfer %s, held %d, %d sent, %d audits", status, held, len(f.payments.Transfers()), audits)
	}
}

// Salary that arrived before any rule was active is split by hand: once,
// whatever the double clicks.
func TestRunNowSplitsWaitingSalary(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	tok, customer := f.verifiedUser("tobi.runnow@example.com")
	f.payIn(customer, "T-flow-6", 10_000_000, "")
	f.payIn(customer, "T-flow-7", 4_000_000, "")
	f.waitFor(`SELECT count(*) = 2 FROM salary.incomes`)
	if code, _ := f.do(http.MethodGet, "/v1/splits/run-now", tok, nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("review before a rule is active: %d", code)
	}
	var preview contracts.RunNowPreviewResponse

	rent := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/wallets", tok, map[string]string{"name": "Rent", "category": "rent"}))
	r := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, map[string]any{"name": "Rent",
		"destination_type": "wallet", "destination_id": rent, "method": "percentage", "basis_points": 2_500, "priority": 1}))
	f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+r+"/activate", tok, nil)
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/splits/run-now", tok, nil), &preview)
	if len(preview.Incomes) != 2 || preview.Incomes[0].Allocated != 2_500_000 || preview.Incomes[1].Allocated != 1_000_000 {
		t.Fatalf("preview %+v", preview)
	}
	first := preview.Incomes[0].Income.ID

	if code, _ := f.do(http.MethodPost, "/v1/splits/run-now", tok, map[string]any{"income_id": first}); code != http.StatusBadRequest {
		t.Errorf("without a key: %d", code)
	}
	f.key = "run-now-1"
	var one, again contracts.RunNowResponse
	_ = json.Unmarshal(f.must(http.StatusCreated, http.MethodPost, "/v1/splits/run-now", tok, map[string]any{"income_id": first}), &one)
	_ = json.Unmarshal(f.must(http.StatusCreated, http.MethodPost, "/v1/splits/run-now", tok, map[string]any{"income_id": first}), &again)
	if len(one.Runs) != 1 || !one.More || len(again.Runs) != 1 || again.Runs[0].ID != one.Runs[0].ID || one.Runs[0].Trigger != "manual" {
		t.Fatalf("first %+v, double click %+v", one, again)
	}
	f.key = "run-now-2"
	if code, _ := f.do(http.MethodPost, "/v1/splits/run-now", tok, map[string]any{"income_id": first}); code != http.StatusConflict {
		t.Errorf("the same income with a new key: %d", code)
	}
	f.key = "run-now-3"
	var all contracts.RunNowResponse
	_ = json.Unmarshal(f.must(http.StatusCreated, http.MethodPost, "/v1/splits/run-now", tok, map[string]any{"all": true}), &all)
	if len(all.Runs) != 1 || all.More || all.Runs[0].ToWallets != 1_000_000 {
		t.Errorf("all %+v", all)
	}
	f.key = "run-now-4"
	if code, _ := f.do(http.MethodPost, "/v1/splits/run-now", tok, map[string]any{"all": true}); code != http.StatusUnprocessableEntity {
		t.Errorf("nothing left: %d", code)
	}
	f.key = ""

	var runs, manual int
	var wallet int64
	f.scan(`SELECT count(*), count(*) FILTER (WHERE trigger = 'manual') FROM splits.runs`, nil, &runs, &manual)
	f.scan(`SELECT a.balance FROM ledger.accounts a JOIN wallet.wallets w ON w.ledger_account_id = a.id`, nil, &wallet)
	if runs != 2 || manual != 2 || wallet != 3_500_000 {
		t.Errorf("%d runs, %d manual, wallet %d", runs, manual, wallet)
	}
}

// A split shows in the history and its detail follows the payout to the
// bank, after the rule and beneficiary are gone.
func TestSplitHistoryAndDetail(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	tok, customer := f.verifiedUser("ada.history@example.com")
	mum := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/beneficiaries", tok, map[string]string{"name": "Mum",
		"category": "family", "bank_code": "044", "account_number": "0123456789"}))
	r := id(t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, map[string]any{"name": "Mum",
		"destination_type": "beneficiary", "destination_id": mum, "method": "fixed", "amount": 2_000_000, "priority": 1}))
	f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+r+"/activate", tok, nil)
	f.payIn(customer, "T-flow-8", 10_000_000, "")
	f.waitFor(`SELECT count(*) = 1 FROM transfers.transfers WHERE status = 'submitted'`)

	var list contracts.SplitRunListResponse
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/splits?limit=1", tok, nil), &list)
	if len(list.Runs) != 1 || list.NextBefore != nil || list.Runs[0].ToBeneficiaries != 2_000_000 || list.Runs[0].Status != "pending" {
		t.Fatalf("history %+v", list)
	}
	f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+r+"/pause", tok, nil)
	f.must(http.StatusNoContent, http.MethodDelete, "/v1/rules/"+r, tok, nil)

	var detail contracts.SplitRunResponse
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/splits/"+list.Runs[0].ID.String(), tok, nil), &detail)
	if len(detail.Items) != 1 {
		t.Fatalf("detail %+v", detail)
	}
	it := detail.Items[0]
	if it.RuleName != "Mum" || it.DestinationName != "Mum" || *it.Amount != 2_000_000 || it.Status != "pending" ||
		it.Transfer == nil || it.Transfer.Status != "submitted" || it.Transfer.Attempt != 1 {
		t.Errorf("item %+v transfer %+v", it, it.Transfer)
	}

	other, _ := f.verifiedUser("bola.history@example.com")
	if code, _ := f.do(http.MethodGet, "/v1/splits/"+list.Runs[0].ID.String(), other, nil); code != http.StatusNotFound {
		t.Errorf("someone else's split: %d", code)
	}
	if code, _ := f.do(http.MethodGet, "/v1/splits/not-a-uuid", tok, nil); code != http.StatusNotFound {
		t.Errorf("bad id: %d", code)
	}
	if code, _ := f.do(http.MethodGet, "/v1/splits?limit=0", tok, nil); code != http.StatusBadRequest {
		t.Errorf("limit 0: %d", code)
	}
}
