package kyc

import (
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
	"github.com/osugodbless/paysplit/internal/platform/validator"
	"github.com/osugodbless/paysplit/migrations"
	"github.com/osugodbless/paysplit/test/fakes"
)

type verifier struct{}

func (verifier) VerifyAccessToken(_ context.Context, token string) (contracts.Principal, error) {
	id, err := uuid.Parse(token)
	if err != nil {
		return contracts.Principal{}, contracts.ErrInvalidSession
	}
	return contracts.Principal{UserID: id, Role: contracts.RoleUser}, nil
}

type env struct {
	t        *testing.T
	svc      *Service
	auditor  *fakes.Auditor
	notifier *fakes.Notifier
	clock    *fakes.Clock
	mux      *http.ServeMux
	pool     *pgxpool.Pool
}

func newEnv(t *testing.T) *env { t.Helper(); return newEnvWith(t, true) }

func newEnvWith(t *testing.T, requireLiveness bool) *env {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	e := &env{t: t, auditor: &fakes.Auditor{}, notifier: &fakes.Notifier{}, clock: fakes.NewClock(t0), pool: pool}
	m := New(Deps{DB: pool, UoW: database.NewUnitOfWork(pool), Auditor: e.auditor, Notifier: e.notifier, Clock: e.clock, Verifier: verifier{},
		Responder: httpx.NewResponder(slog.New(slog.NewTextHandler(io.Discard, nil))), RequireLiveness: requireLiveness})
	e.svc = m.service
	e.mux = http.NewServeMux()
	m.RegisterRoutes(e.mux)
	return e
}

func (e *env) result(user uuid.UUID, check, outcome string) error {
	e.clock.Advance(time.Minute)
	return e.svc.ApplyProviderResult(e.t.Context(), user, contracts.ProviderResult{Provider: "dojah", Check: check,
		Outcome: outcome, Reference: "ref-" + outcome})
}

func (e *env) status(user uuid.UUID) (int, map[string]json.RawMessage) {
	req := httptest.NewRequestWithContext(e.t.Context(), http.MethodGet, "/v1/kyc/status", nil)
	req.Header.Set("Authorization", "Bearer "+user.String())
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	var body struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body.Data
}

func TestVerificationFlow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	u := uuid.Must(uuid.NewV7())

	if err := e.svc.RequireFinancial(ctx, u); !errors.Is(err, contracts.ErrKYCRequired) {
		t.Fatalf("new user may use money: %v", err)
	}
	code, st := e.status(u)
	if code != http.StatusOK || string(st["status"]) != `"not_started"` || string(st["identifier"]) != "null" ||
		!strings.Contains(string(st["next_step"]), "start_verification") {
		t.Fatalf("new user status %d %v", code, st)
	}
	var el contracts.EligibilityStatus
	_ = json.Unmarshal(st["eligibility"], &el)
	if el.CanUseFinancialActions || el.Tier != 0 || el.PerTransactionLimit != 0 || el.DailyLimit != 0 {
		t.Fatalf("unverified eligibility %+v", el)
	}

	check := onboarding{e.svc}
	if done, err := check.StepDone(ctx, u); check.Step() != contracts.StepKYC || done || err != nil {
		t.Fatalf("onboarding step %s done=%v before verifying, %v", check.Step(), done, err)
	}
	if err := e.svc.Begin(ctx, u, "bvn", "22222222229"); err != nil {
		t.Fatal(err)
	}
	if err := e.result(u, "lookup", "not_found"); err != nil {
		t.Fatal(err)
	}
	_, st = e.status(u)
	if string(st["status"]) != `"action_required"` || !strings.Contains(string(st["next_step"]), "retry_identity") {
		t.Fatalf("after a failed lookup: %v", st)
	}
	if err := e.svc.Begin(ctx, u, "nin", "70123456789"); err != nil {
		t.Fatalf("switching to NIN: %v", err)
	}
	if err := e.result(u, "lookup", "found"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Begin(ctx, u, "bvn", "22222222229"); !errors.Is(err, contracts.ErrKYCTransitionNotAllowed) {
		t.Fatalf("restart after identity passed: %v", err)
	}
	_, st = e.status(u)
	if string(st["identifier"]) != `"*******6789"` || string(st["method"]) != `"nin"` ||
		string(st["identity_verified"]) != "true" || !strings.Contains(string(st["next_step"]), "complete_liveness") {
		t.Fatalf("after identity: %v", st)
	}
	if err := e.result(u, "liveness", "passed"); err != nil {
		t.Fatal(err)
	}
	if err := e.result(u, "liveness", "passed"); err != nil {
		t.Fatalf("duplicate result: %v", err)
	}
	if err := e.svc.RequireFinancial(ctx, u); err != nil {
		t.Fatalf("approved user refused: %v", err)
	}
	if done, err := check.StepDone(ctx, u); !done || err != nil {
		t.Fatalf("onboarding step not done after approval: %v", err)
	}
	_, st = e.status(u)
	_ = json.Unmarshal(st["eligibility"], &el)
	if string(st["status"]) != `"approved"` || string(st["next_step"]) != "null" || !el.CanUseFinancialActions ||
		el.Tier != 1 || el.PerTransactionLimit != 100000000 || el.DailyLimit != 500000000 {
		t.Fatalf("approved status %v %+v", st, el)
	}

	var changes []string
	for _, ev := range e.auditor.Events() {
		if ev.Action != "kyc.status_changed" || ev.EntityID != u {
			t.Errorf("audit %+v", ev)
		}
		changes = append(changes, ev.Metadata["from"]+">"+ev.Metadata["to"])
		for _, v := range ev.Metadata {
			if strings.Contains(v, "22222222229") || strings.Contains(v, "70123456789") {
				t.Errorf("audit holds an identifier: %v", ev.Metadata)
			}
		}
	}
	want := "not_started>in_progress in_progress>action_required action_required>in_progress in_progress>in_progress in_progress>approved"
	if strings.Join(changes, " ") != want {
		t.Errorf("audit trail %q", strings.Join(changes, " "))
	}

	if err := e.result(u, "decision", "denied"); !errors.Is(err, contracts.ErrKYCTransitionNotAllowed) {
		t.Errorf("deny after approval: %v", err)
	}
	if err := e.svc.ApplyProviderResult(ctx, u, contracts.ProviderResult{Provider: "paysplit", Check: "reverification",
		Outcome: "required"}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RequireFinancial(ctx, u); !errors.Is(err, contracts.ErrKYCRequired) {
		t.Fatalf("reverification still allowed money: %v", err)
	}
}

func TestBeginValidates(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	tests := []struct{ method, id, field string }{
		{"passport", "22222222229", "method"},
		{"bvn", "2222222222", "identifier"},
		{"nin", "2222222222a", "identifier"},
		{"bvn", "", "identifier"},
	}
	for _, tt := range tests {
		err := e.svc.Begin(t.Context(), u, tt.method, tt.id)
		var v *validator.Validator
		if !errors.As(err, &v) || v.Errors[tt.field] == "" {
			t.Errorf("%s %q: %v", tt.method, tt.id, err)
		}
	}
	if _, st := e.status(u); string(st["status"]) != `"not_started"` {
		t.Errorf("invalid input changed status: %s", st["status"])
	}
}

func TestUnmappedResultChangesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	if err := e.svc.Begin(t.Context(), u, "bvn", "22222222229"); err != nil {
		t.Fatal(err)
	}
	if err := e.result(u, "lookup", "probably"); err == nil {
		t.Fatal("unmapped result accepted")
	}
	if _, st := e.status(u); string(st["status"]) != `"in_progress"` {
		t.Errorf("status %s", st["status"])
	}
}

func TestConcurrentResultsApplyOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	if err := e.svc.Begin(t.Context(), u, "bvn", "22222222229"); err != nil {
		t.Fatal(err)
	}
	if err := e.result(u, "lookup", "found"); err != nil {
		t.Fatal(err)
	}
	before := len(e.auditor.Events())
	// Holding the row makes every result read before any can write, so
	// only the per-user lock keeps them from all applying.
	tx, err := e.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM kyc.profiles WHERE user_id = $1 FOR UPDATE`, u); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := e.svc.ApplyProviderResult(t.Context(), u, contracts.ProviderResult{Provider: "dojah",
				Check: "liveness", Outcome: "passed"}); err != nil {
				t.Error(err)
			}
		})
	}
	time.Sleep(300 * time.Millisecond)
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if n := len(e.auditor.Events()) - before; n != 1 {
		t.Errorf("%d status changes recorded, want 1", n)
	}
}

func TestStatusNeedsAuth(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/kyc/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status %d", rec.Code)
	}
}

func TestIdentityAloneApprovesWhenLivenessIsOff(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, false)
	u := uuid.Must(uuid.NewV7())
	if err := e.svc.Begin(t.Context(), u, "bvn", "22222222229"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RequireFinancial(t.Context(), u); !errors.Is(err, contracts.ErrKYCRequired) {
		t.Fatalf("started but unverified user may use money: %v", err)
	}
	if err := e.result(u, "lookup", "found"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RequireFinancial(t.Context(), u); err != nil {
		t.Fatalf("verified user refused: %v", err)
	}
	_, st := e.status(u)
	if string(st["status"]) != `"approved"` || string(st["liveness_verified"]) != "false" || string(st["next_step"]) != "null" {
		t.Errorf("status %v", st)
	}
}
