package reconciliation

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
	"github.com/osugodbless/paysplit/migrations"
	"github.com/osugodbless/paysplit/test/fakes"
)

var start = time.Date(2026, 12, 20, 2, 0, 0, 0, time.UTC)

// check is a fake whose findings and error each test sets.
type check struct {
	name  string
	mu    sync.Mutex
	found []contracts.ReconciliationFinding
	err   error
	calls int
}

func (c *check) Name() string { return c.name }

func (c *check) Check(context.Context) ([]contracts.ReconciliationFinding, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	return c.found, c.err
}

func (c *check) set(err error, found ...contracts.ReconciliationFinding) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.found, c.err = found, err
}

type env struct {
	t       *testing.T
	pool    *pgxpool.Pool
	svc     *Service
	clock   *fakes.Clock
	auditor *fakes.Auditor
	ledger  *check
	other   *check
	mux     *http.ServeMux
	worker  *Worker
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	e := &env{t: t, pool: pool, clock: fakes.NewClock(start), auditor: &fakes.Auditor{}, ledger: &check{name: "ledger"},
		other: &check{name: "transfers"}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := New(Deps{DB: pool, UoW: database.NewUnitOfWork(pool), Checks: []contracts.ReconciliationCheck{e.ledger, e.other},
		Auditor: e.auditor, Clock: e.clock, IDs: uuid.NewV7, Log: log, Verifier: verifier{},
		Responder: httpx.NewResponder(log)})
	e.svc, e.worker = m.service, m.Worker()
	e.mux = http.NewServeMux()
	m.RegisterRoutes(e.mux)
	return e
}

func drift(account uuid.UUID, expected, actual int64) contracts.ReconciliationFinding {
	return contracts.ReconciliationFinding{Kind: contracts.FindingBalanceDrift, EntityType: "ledger_account", EntityID: account,
		Expected: expected, Actual: actual, Detail: "drifted"}
}

func (e *env) run() contracts.ReconciliationRunResponse {
	e.t.Helper()
	r, err := e.svc.Run(e.t.Context(), triggerScheduled, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) actions() map[string]int {
	out := map[string]int{}
	for _, ev := range e.auditor.Events() {
		out[ev.Action]++
	}
	return out
}

func (e *env) overview() contracts.ReconciliationResponse {
	e.t.Helper()
	o, err := e.svc.Overview(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	return o
}

// A disagreement is one finding from the run that first sees it until the
// run that no longer does; each change is audited once.
func TestFindingsOpenStayAndClear(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a, b := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())

	if r := e.run(); r.Status != statusClean || r.Found != 0 || r.FinishedAt == nil || r.Trigger != triggerScheduled {
		t.Fatalf("clean run %+v", r)
	}

	e.clock.Advance(time.Hour)
	// The same disagreement twice in one run counts once.
	e.ledger.set(nil, drift(a, 100, 101), drift(b, 0, 5), drift(a, 100, 101))
	r := e.run()
	if r.Status != statusFindings || r.Found != 2 || r.New != 2 || r.Cleared != 0 {
		t.Fatalf("first findings %+v", r)
	}
	firstSeen := e.clock.Now().UTC()

	e.clock.Advance(time.Hour)
	e.ledger.set(nil, drift(a, 100, 150))
	r = e.run()
	if r.Found != 1 || r.New != 0 || r.Cleared != 1 {
		t.Fatalf("second run %+v", r)
	}
	o := e.overview()
	if len(o.OpenFindings) != 1 {
		t.Fatalf("open %+v", o.OpenFindings)
	}
	f := o.OpenFindings[0]
	if f.EntityID != a || f.Check != "ledger" || f.Actual != 150 || !f.FirstSeenAt.Equal(firstSeen) ||
		!f.LastSeenAt.Equal(e.clock.Now().UTC()) || f.ResolvedAt != nil {
		t.Errorf("kept finding %+v", f)
	}
	var rows, resolved int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*), count(resolved_at) FROM reconciliation.findings`).Scan(&rows, &resolved); err != nil {
		t.Fatal(err)
	}
	if rows != 2 || resolved != 1 {
		t.Errorf("%d finding rows, %d resolved", rows, resolved)
	}

	// Fixed, then back again: a new finding.
	e.clock.Advance(time.Hour)
	e.ledger.set(nil)
	if r := e.run(); r.Status != statusClean || r.Cleared != 1 {
		t.Errorf("fixed %+v", r)
	}
	e.ledger.set(nil, drift(a, 100, 101))
	if r := e.run(); r.New != 1 {
		t.Errorf("back again %+v", r)
	}
	got := e.actions()
	if got["reconciliation.mismatch_found"] != 3 || got["reconciliation.mismatch_cleared"] != 2 || got["reconciliation.ran"] != 5 {
		t.Errorf("audit %v", got)
	}
	for _, ev := range e.auditor.Events() {
		if ev.ActorType != contracts.ActorSystem {
			t.Errorf("scheduled run audited as %s", ev.ActorType)
		}
		if ev.Action == "reconciliation.mismatch_found" && (ev.Metadata["kind"] != contracts.FindingBalanceDrift ||
			ev.Metadata["entity_type"] != "ledger_account" || ev.Metadata["check"] != "ledger") {
			t.Errorf("finding audit %+v", ev)
		}
	}
	if o := e.overview(); len(o.Runs) != 5 || o.Runs[0].New != 1 || o.Runs[4].Status != statusClean {
		t.Errorf("runs, newest first: %+v", o.Runs)
	}
}

// A check that errors fails the run but keeps its open findings; the
// other checks' results still count.
func TestFailedCheckKeepsItsFindings(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a, x := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	e.ledger.set(nil, drift(a, 1, 2))
	e.other.set(nil, contracts.ReconciliationFinding{Kind: "transfer_status", EntityType: "transfer", EntityID: x})
	e.run()

	e.clock.Advance(time.Hour)
	e.ledger.set(errors.New("connection reset"))
	e.other.set(nil)
	r := e.run()
	if r.Status != statusFailed || !strings.Contains(r.Error, "ledger: connection reset") || r.Cleared != 1 {
		t.Fatalf("run with a failed check %+v", r)
	}
	o := e.overview()
	if len(o.OpenFindings) != 1 || o.OpenFindings[0].EntityID != a {
		t.Errorf("open after a failed check %+v", o.OpenFindings)
	}
}

// Only one run at a time; one left running by a stopped process gives way
// after an hour.
func TestOneRunAtATime(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	stuck := uuid.Must(uuid.NewV7())
	if _, err := e.pool.Exec(t.Context(), `INSERT INTO reconciliation.runs (id, trigger, status, started_at)
		VALUES ($1, 'scheduled', 'running', $2)`, stuck, start.Add(-30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Run(t.Context(), triggerScheduled, nil); !errors.Is(err, contracts.ErrReconciliationRunning) {
		t.Fatalf("while another runs: %v", err)
	}
	if ran, err := e.worker.RunDue(t.Context()); err != nil || ran {
		t.Errorf("worker while another runs: %v %v", ran, err)
	}
	e.clock.Advance(31 * time.Minute)
	if r := e.run(); r.Status != statusClean {
		t.Errorf("after the stuck run %+v", r)
	}
	var status, reason string
	if err := e.pool.QueryRow(t.Context(), `SELECT status, error FROM reconciliation.runs WHERE id = $1`, stuck).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	if status != statusFailed || reason != "stopped before finishing" {
		t.Errorf("stuck run %s %q", status, reason)
	}
}

// Recording that fails doesn't leave the run blocking the next one.
func TestRecordingFailureFailsTheRun(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ledger.set(nil, drift(uuid.Must(uuid.NewV7()), 1, 2))
	e.auditor.Err = errors.New("audit down")
	if _, err := e.svc.Run(t.Context(), triggerScheduled, nil); err == nil {
		t.Fatal("run recorded without its audit")
	}
	e.auditor.Err = nil
	if r := e.run(); r.Status != statusFindings || r.New != 1 {
		t.Errorf("next run %+v", r)
	}
	o := e.overview()
	if len(o.Runs) != 2 || o.Runs[1].Status != statusFailed || !strings.Contains(o.Runs[1].Error, "audit down") || o.Runs[1].Found != 0 {
		t.Errorf("failed run %+v", o.Runs)
	}
}

// The worker runs once a day; after a failure it tries again in an hour.
func TestWorkerSchedule(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	due := func(want bool) {
		t.Helper()
		ran, err := e.worker.RunDue(t.Context())
		if err != nil || ran != want {
			t.Fatalf("at %s: ran %v, want %v (%v)", e.clock.Now(), ran, want, err)
		}
	}
	due(true)
	e.clock.Advance(23 * time.Hour)
	due(false)
	e.clock.Advance(time.Hour + time.Minute)
	e.ledger.set(errors.New("timeout"))
	due(true)
	e.clock.Advance(30 * time.Minute)
	due(false)
	e.clock.Advance(31 * time.Minute)
	e.ledger.set(nil)
	due(true)
	if e.ledger.calls != 3 {
		t.Errorf("%d check calls", e.ledger.calls)
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	w := &Worker{s: e.svc, log: e.worker.log, every: time.Millisecond}
	go func() { done <- w.Run(ctx) }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Errorf("worker stop: %v", err)
	}
}

// verifier treats "admin:<id>" as an admin session and "<id>" as a
// customer.
type verifier struct{}

func (verifier) VerifyAccessToken(_ context.Context, token string) (contracts.Principal, error) {
	role := contracts.RoleUser
	if rest, ok := strings.CutPrefix(token, "admin:"); ok {
		token, role = rest, contracts.RoleAdmin
	}
	id, err := uuid.Parse(token)
	if err != nil {
		return contracts.Principal{}, contracts.ErrInvalidSession
	}
	return contracts.Principal{UserID: id, Role: role}, nil
}

func (e *env) serve(method, path, token string) (int, json.RawMessage, string) {
	e.t.Helper()
	req := httptest.NewRequestWithContext(e.t.Context(), method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	var body struct {
		Data  json.RawMessage `json:"data"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	code := ""
	if body.Error != nil {
		code = body.Error.Code
	}
	return rec.Code, body.Data, code
}

func TestHandlers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	admin := uuid.Must(uuid.NewV7())
	token := "admin:" + admin.String()
	e.ledger.set(nil, drift(uuid.Must(uuid.NewV7()), 10, 20))

	status, data, _ := e.serve(http.MethodPost, "/v1/admin/reconciliation/run", token)
	var r contracts.ReconciliationRunResponse
	if err := json.Unmarshal(data, &r); err != nil || status != http.StatusCreated || r.Trigger != triggerManual || r.New != 1 {
		t.Fatalf("run: %d %s", status, data)
	}
	for _, ev := range e.auditor.Events() {
		if ev.ActorType != contracts.ActorAdmin || ev.ActorID != admin {
			t.Errorf("manual run audited as %s %s", ev.ActorType, ev.ActorID)
		}
	}
	status, data, _ = e.serve(http.MethodGet, "/v1/admin/reconciliation", token)
	var o contracts.ReconciliationResponse
	if err := json.Unmarshal(data, &o); err != nil || status != http.StatusOK || len(o.Runs) != 1 || len(o.OpenFindings) != 1 ||
		o.OpenFindings[0].Expected != 10 || o.OpenFindings[0].Actual != 20 {
		t.Errorf("overview: %d %s", status, data)
	}

	if _, err := e.pool.Exec(t.Context(), `INSERT INTO reconciliation.runs (id, trigger, status, started_at)
		VALUES ($1, 'scheduled', 'running', $2)`, uuid.Must(uuid.NewV7()), e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	customer := uuid.Must(uuid.NewV7()).String()
	for _, tt := range []struct {
		method, path, token string
		status              int
		code                string
	}{
		{http.MethodPost, "/v1/admin/reconciliation/run", token, http.StatusConflict, "reconciliation_running"},
		{http.MethodPost, "/v1/admin/reconciliation/run", customer, http.StatusForbidden, "admin_required"},
		{http.MethodGet, "/v1/admin/reconciliation", customer, http.StatusForbidden, "admin_required"},
		{http.MethodGet, "/v1/admin/reconciliation", "", http.StatusUnauthorized, "unauthenticated"},
	} {
		if status, _, code := e.serve(tt.method, tt.path, tt.token); status != tt.status || code != tt.code {
			t.Errorf("%s %s: %d %q, want %d %q", tt.method, tt.path, status, code, tt.status, tt.code)
		}
	}
}
