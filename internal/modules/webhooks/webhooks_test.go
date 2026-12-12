package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/migrations"
	"github.com/osugodbless/paysplit/test/fakes"
)

var start = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

// verifier accepts the signature "good".
type verifier struct{}

func (verifier) Verify(_ []byte, sig string) error {
	if sig != "good" {
		return contracts.ErrInvalidSignature
	}
	return nil
}

type env struct {
	t     *testing.T
	m     *Module
	pool  *pgxpool.Pool
	clock *fakes.Clock
	mux   *http.ServeMux
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e := &env{t: t, pool: pool, clock: fakes.NewClock(start)}
	e.m = New(Deps{DB: pool, Verifiers: map[string]contracts.WebhookVerifier{ProviderPaystack: verifier{}},
		Clock: e.clock, IDs: uuid.NewV7, Responder: httpx.NewResponder(log), Log: log})
	e.mux = http.NewServeMux()
	e.m.RegisterRoutes(e.mux)
	return e
}

func (e *env) post(body, sig string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(e.t.Context(), http.MethodPost, "/v1/webhooks/paystack", strings.NewReader(body))
	if sig != "" {
		req.Header.Set("Paystack-Signature", sig)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func (e *env) process() int {
	e.t.Helper()
	n, err := e.m.Worker().ProcessDue(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

type row struct {
	Type, Status string
	Attempts     int
	LastError    *string
}

func (e *env) rows() []row {
	e.t.Helper()
	rs, err := e.pool.Query(e.t.Context(), `SELECT event_type, status, attempts, last_error FROM webhooks.events ORDER BY received_at, id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rs.Close()
	var out []row
	for rs.Next() {
		var r row
		if err := rs.Scan(&r.Type, &r.Status, &r.Attempts, &r.LastError); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rs.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func event(typ string, id int) string {
	return fmt.Sprintf(`{"event": %q, "data": {"id": %d, "status": "x"}}`, typ, id)
}

// recorder records the events it handles and fails while fail returns an error.
type recorder struct {
	mu   sync.Mutex
	seen []string
	fail func(contracts.WebhookEvent) error
}

func (r *recorder) HandleWebhook(_ context.Context, e contracts.WebhookEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		if err := r.fail(e); err != nil {
			return err
		}
	}
	var body struct {
		Data struct{ ID int } `json:"data"`
	}
	_ = json.Unmarshal(e.Payload, &body)
	r.seen = append(r.seen, fmt.Sprintf("%s:%d", e.Type, body.Data.ID))
	return nil
}

func (r *recorder) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.seen...)
}

func TestBadSignaturesAreRefusedAndNotStored(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, sig := range []string{"", "bad"} {
		rec := e.post(event("transfer.success", 1), sig)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "invalid_signature") {
			t.Errorf("signature %q: %d %s", sig, rec.Code, rec.Body)
		}
	}
	if rows := e.rows(); len(rows) != 0 {
		t.Errorf("stored %v", rows)
	}
}

func TestBodiesAreCheckedOnlyAfterTheSignature(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if rec := e.post(`not json`, "bad"); rec.Code != http.StatusUnauthorized {
		t.Errorf("unsigned garbage: %d", rec.Code)
	}
	for _, body := range []string{`not json`, `{"data": {}}`, `{"event": ""}`, `[1]`} {
		if rec := e.post(body, "good"); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := e.post(`{"event":"x","pad":"`+strings.Repeat("a", httpx.MaxBodyBytes)+`"}`, "good"); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("huge body: %d", rec.Code)
	}
}

func TestStoreThenProcessOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := &recorder{}
	if err := e.m.Handle(ProviderPaystack, "transfer.success", h); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		rec := e.post(event("transfer.success", 7), "good")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"received"`) {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	}
	if rows := e.rows(); len(rows) != 1 || rows[0].Status != "pending" || len(h.got()) != 0 {
		t.Fatalf("before processing: %v, handled %v", rows, h.got())
	}
	e.process()
	e.post(event("transfer.success", 7), "good")
	e.process()
	if got := h.got(); len(got) != 1 || got[0] != "transfer.success:7" {
		t.Errorf("handled %v", got)
	}
	if rows := e.rows(); len(rows) != 1 || rows[0].Status != "processed" || rows[0].Attempts != 1 {
		t.Errorf("rows %v", rows)
	}
}

func TestEventsWithoutAHandlerAreIgnored(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.post(event("subscription.create", 1), "good")
	e.process()
	if rows := e.rows(); rows[0].Status != "ignored" {
		t.Errorf("rows %v", rows)
	}
}

func TestOutOfOrderEventsAreAllProcessedInArrivalOrder(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := &recorder{}
	for _, typ := range []string{"transfer.success", "transfer.reversed"} {
		if err := e.m.Handle(ProviderPaystack, typ, h); err != nil {
			t.Fatal(err)
		}
	}
	// The reversal arrives before the success it reverses.
	e.post(event("transfer.reversed", 9), "good")
	e.clock.Advance(time.Second)
	e.post(event("transfer.success", 9), "good")
	e.process()
	if got := strings.Join(h.got(), " "); got != "transfer.reversed:9 transfer.success:9" {
		t.Errorf("handled %q", got)
	}
}

func TestHandlerFailuresAreRetriedWithBackoff(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	fails := 2
	h := &recorder{fail: func(contracts.WebhookEvent) error {
		if fails > 0 {
			fails--
			return errors.New("ledger busy")
		}
		return nil
	}}
	if err := e.m.Handle(ProviderPaystack, "transfer.failed", h); err != nil {
		t.Fatal(err)
	}
	e.post(event("transfer.failed", 3), "good")
	e.process()
	if r := e.rows()[0]; r.Status != "pending" || r.Attempts != 1 || r.LastError == nil || *r.LastError != "ledger busy" {
		t.Fatalf("after one failure %+v", r)
	}
	if n := e.process(); n != 0 {
		t.Fatal("retried before its backoff")
	}
	e.clock.Advance(backoff(1))
	e.process()
	e.clock.Advance(backoff(2))
	e.process()
	if r := e.rows()[0]; r.Status != "processed" || r.Attempts != 3 || len(h.got()) != 1 {
		t.Errorf("after recovery %+v, handled %v", r, h.got())
	}
}

func TestPermanentFailuresWaitForReplay(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	broken := true
	h := &recorder{fail: func(contracts.WebhookEvent) error {
		if broken {
			return contracts.ErrBusinessRule
		}
		return nil
	}}
	if err := e.m.Handle(ProviderPaystack, "charge.success", h); err != nil {
		t.Fatal(err)
	}
	e.post(event("charge.success", 5), "good")
	e.process()
	if r := e.rows()[0]; r.Status != "failed" || r.Attempts != 1 {
		t.Fatalf("%+v", r)
	}
	var id uuid.UUID
	if err := e.pool.QueryRow(t.Context(), `SELECT id FROM webhooks.events`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	broken = false
	if err := e.m.Service().Replay(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	e.process()
	if r := e.rows()[0]; r.Status != "processed" || len(h.got()) != 1 {
		t.Errorf("after replay %+v", r)
	}
	if err := e.m.Service().Replay(t.Context(), id); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("replaying a processed event: %v", err)
	}
	if err := e.m.Service().Replay(t.Context(), uuid.Must(uuid.NewV7())); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("replaying an unknown event: %v", err)
	}
}

func TestRetriesStopAfterMaxAttempts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := &recorder{fail: func(contracts.WebhookEvent) error { panic("boom") }}
	if err := e.m.Handle(ProviderPaystack, "transfer.success", h); err != nil {
		t.Fatal(err)
	}
	e.post(event("transfer.success", 1), "good")
	for i := 1; i <= maxAttempts; i++ {
		if n := e.process(); n != 1 {
			t.Fatalf("attempt %d claimed %d", i, n)
		}
		e.clock.Advance(maxBackoff)
	}
	if r := e.rows()[0]; r.Status != "failed" || r.Attempts != maxAttempts || *r.LastError != "webhook handler panicked" {
		t.Errorf("%+v", r)
	}
	if n := e.process(); n != 0 {
		t.Error("a failed event was claimed again")
	}
}

func TestConcurrentWorkersHandleEachEventOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var calls atomic.Int32
	if err := e.m.Handle(ProviderPaystack, "charge.success", contracts.WebhookHandlerFunc(func(context.Context, contracts.WebhookEvent) error {
		calls.Add(1)
		return nil
	})); err != nil {
		t.Fatal(err)
	}
	for i := range 30 {
		e.post(event("charge.success", i), "good")
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				n, err := e.m.Worker().ProcessDue(t.Context())
				if err != nil {
					t.Error(err)
				}
				if n == 0 {
					return
				}
			}
		})
	}
	wg.Wait()
	if calls.Load() != 30 {
		t.Errorf("%d calls for 30 events", calls.Load())
	}
}

func TestRunWakesOnANewEvent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	done := make(chan string, 1)
	if err := e.m.Handle(ProviderPaystack, "charge.success", contracts.WebhookHandlerFunc(func(_ context.Context, ev contracts.WebhookEvent) error {
		done <- ev.Type
		return nil
	})); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan error, 1)
	go func() { stopped <- e.m.Worker().Run(ctx) }()
	time.Sleep(50 * time.Millisecond) // let the first, empty poll pass
	e.post(event("charge.success", 1), "good")
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not wake for a new event")
	}
	cancel()
	if err := <-stopped; err != nil {
		t.Errorf("Run: %v", err)
	}
}

func TestHandleRefusesASecondHandler(t *testing.T) {
	t.Parallel()
	m := New(Deps{})
	h := &recorder{}
	if err := m.Handle(ProviderPaystack, "charge.success", h); err != nil {
		t.Fatal(err)
	}
	if err := m.Handle(ProviderPaystack, "charge.success", h); err == nil {
		t.Error("second handler accepted")
	}
}

func TestEventKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		typ, data string
		want      string
	}{
		{"transfer.success", `{"id": 860703114}`, "transfer.success:860703114"},
		{"transfer.success", `{"id": "TRF_1"}`, "transfer.success:TRF_1"},
		{"transfer.reversed", `{"id": 860703114}`, "transfer.reversed:860703114"},
		{"dedicatedaccount.assign.success", `{"customer": {"id": 1}}`, "sha256:"},
		{"x", `{"id": 1.5}`, "sha256:"},
		{"x", `{"id": ""}`, "sha256:"},
		{"x", `null`, "sha256:"},
	}
	for _, tt := range tests {
		got := eventKey(tt.typ, json.RawMessage(tt.data), []byte(tt.typ+tt.data))
		if !strings.HasPrefix(got, tt.want) || tt.want == "sha256:" && len(got) != len("sha256:")+64 {
			t.Errorf("%s %s: %s", tt.typ, tt.data, got)
		}
	}
	if eventKey("x", nil, []byte("a")) == eventKey("x", nil, []byte("b")) {
		t.Error("different bodies share a key")
	}
}

func TestBackoff(t *testing.T) {
	t.Parallel()
	for attempts, want := range map[int]time.Duration{1: 30 * time.Second, 2: time.Minute, 3: 2 * time.Minute, 20: time.Hour} {
		if got := backoff(attempts); got != want {
			t.Errorf("backoff(%d) = %s, want %s", attempts, got, want)
		}
	}
}
