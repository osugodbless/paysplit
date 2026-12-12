package idempotency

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
	"sync/atomic"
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

// verifier treats the bearer token as the user id.
type verifier struct{}

func (verifier) VerifyAccessToken(_ context.Context, token string) (contracts.Principal, error) {
	id, err := uuid.Parse(token)
	if err != nil {
		return contracts.Principal{}, contracts.ErrInvalidSession
	}
	return contracts.Principal{UserID: id}, nil
}

// order is the request body: how the handler under test should answer.
type order struct {
	Amount int64  `json:"amount"`
	Status int    `json:"status"`
	Fail   string `json:"fail,omitempty"` // "panic" or "sql"
}

type harness struct {
	t     *testing.T
	pool  *pgxpool.Pool
	clock *fakes.Clock
	h     http.Handler
	runs  atomic.Int32
	// entered and gate, when set, hold the handler mid-request.
	entered chan struct{}
	gate    chan struct{}
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	if _, err := pool.Exec(t.Context(), `CREATE TABLE public.effects (amount bigint NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	hs := &harness{t: t, pool: pool, clock: fakes.NewClock(start)}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	res := httpx.NewResponder(log)
	m := New(Deps{DB: pool, UoW: database.NewUnitOfWork(pool), Clock: hs.clock,
		IDs: contracts.IDGenerator(uuid.NewV7), Responder: res, Log: log})
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hs.runs.Add(1)
		if hs.entered != nil {
			hs.entered <- struct{}{}
			// A run that should never have started fails the test instead
			// of hanging it.
			select {
			case <-hs.gate:
			case <-time.After(5 * time.Second):
			}
		}
		var o order
		if err := json.NewDecoder(r.Body).Decode(&o); err != nil {
			res.Error(w, r, contracts.ErrInvalidInput)
			return
		}
		q := database.FromContext(r.Context(), pool)
		if _, err := q.Exec(r.Context(), `INSERT INTO public.effects (amount) VALUES ($1)`, o.Amount); err != nil {
			res.Error(w, r, err)
			return
		}
		switch o.Fail {
		case "panic":
			panic("handler blew up")
		case "sql":
			_, _ = q.Exec(r.Context(), `SELECT 1/0`)
			res.Error(w, r, contracts.ErrConflict)
			return
		}
		res.Data(w, r, o.Status, map[string]any{"amount": o.Amount, "run": hs.runs.Load()})
	})
	hs.h = httpx.Chain(inner, httpx.RequestID, httpx.RequireAuth(verifier{}, res), m.Middleware().Wrap)
	return hs
}

func (hs *harness) do(user uuid.UUID, key string, body order) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	return hs.raw(user, key, "/v1/transfers", b)
}

func (hs *harness) raw(user uuid.UUID, key, path string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+user.String())
	if key != "" {
		req.Header.Set(contracts.IdempotencyKeyHeader, key)
	}
	rec := httptest.NewRecorder()
	hs.h.ServeHTTP(rec, req)
	return rec
}

func (hs *harness) effects() int {
	var n int
	if err := hs.pool.QueryRow(hs.t.Context(), `SELECT count(*) FROM public.effects`).Scan(&n); err != nil {
		hs.t.Fatal(err)
	}
	return n
}

func errCode(rec *httptest.ResponseRecorder) string {
	var env struct {
		Error struct{ Code string } `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	return env.Error.Code
}

func TestReplayReturnsTheStoredResponse(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	ada := uuid.Must(uuid.NewV7())
	first := hs.do(ada, "k-1", order{Amount: 500000, Status: 201})
	if first.Code != 201 || first.Header().Get(ReplayedHeader) != "" {
		t.Fatalf("first: %d %v", first.Code, first.Header())
	}
	hs.clock.Advance(23 * time.Hour)
	again := hs.do(ada, "k-1", order{Amount: 500000, Status: 201})
	if again.Code != 201 || again.Body.String() != first.Body.String() ||
		again.Header().Get(ReplayedHeader) != "true" || again.Header().Get("Content-Type") != "application/json" {
		t.Errorf("replay: %d %v %s, want %s", again.Code, again.Header(), again.Body, first.Body)
	}
	if hs.runs.Load() != 1 || hs.effects() != 1 {
		t.Errorf("runs %d, effects %d; want 1 and 1", hs.runs.Load(), hs.effects())
	}
}

func TestKeyRules(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	ada, grace := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	hs.do(ada, "k-1", order{Amount: 100, Status: 201})

	tests := []struct {
		name   string
		user   uuid.UUID
		key    string
		path   string
		body   order
		status int
		code   string
	}{
		{"different body", ada, "k-1", "/v1/transfers", order{Amount: 101, Status: 201}, 422, "idempotency_key_reused"},
		{"different path", ada, "k-1", "/v1/other", order{Amount: 100, Status: 201}, 422, "idempotency_key_reused"},
		{"missing key", ada, "", "/v1/transfers", order{Amount: 100, Status: 201}, 400, "idempotency_key_required"},
		{"key with a space", ada, "a b", "/v1/transfers", order{Amount: 100, Status: 201}, 400, "idempotency_key_required"},
		{"key too long", ada, strings.Repeat("k", 256), "/v1/transfers", order{Amount: 100, Status: 201}, 400, "idempotency_key_required"},
		{"non-ASCII key", ada, "kéy", "/v1/transfers", order{Amount: 100, Status: 201}, 400, "idempotency_key_required"},
		{"longest key", ada, strings.Repeat("k", 255), "/v1/transfers", order{Amount: 100, Status: 201}, 201, ""},
		{"same key, other user", grace, "k-1", "/v1/transfers", order{Amount: 100, Status: 201}, 201, ""},
	}
	for _, tt := range tests {
		b, _ := json.Marshal(tt.body)
		rec := hs.raw(tt.user, tt.key, tt.path, b)
		if rec.Code != tt.status || errCode(rec) != tt.code {
			t.Errorf("%s: %d %s, want %d %q", tt.name, rec.Code, rec.Body, tt.status, tt.code)
		}
	}
	if hs.runs.Load() != 3 {
		t.Errorf("handler ran %d times, want 3", hs.runs.Load())
	}
}

func TestUnauthenticatedNeverReachesTheStore(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/transfers", strings.NewReader("{}"))
	req.Header.Set(contracts.IdempotencyKeyHeader, "k")
	rec := httptest.NewRecorder()
	hs.h.ServeHTTP(rec, req)
	if rec.Code != 401 || hs.runs.Load() != 0 {
		t.Errorf("%d, runs %d", rec.Code, hs.runs.Load())
	}
}

func TestFailuresAndRetries(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		first       order
		firstStatus int
		replayed    bool // the retry is a replay rather than a fresh run
		effects     int  // rows after the first request
	}{
		{"client error is kept with its effects", order{Amount: 1, Status: 422}, 422, true, 1},
		{"server error rolls back and frees the key", order{Amount: 1, Status: 503}, 503, false, 0},
		{"aborted transaction keeps the answer, not the effects", order{Amount: 1, Fail: "sql"}, 409, true, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			hs := newHarness(t)
			ada := uuid.Must(uuid.NewV7())
			first := hs.do(ada, "k", tt.first)
			if first.Code != tt.firstStatus || hs.effects() != tt.effects {
				t.Fatalf("first: %d %s, effects %d", first.Code, first.Body, hs.effects())
			}
			retry := hs.do(ada, "k", tt.first)
			if got := retry.Header().Get(ReplayedHeader) == "true"; got != tt.replayed || retry.Code != tt.firstStatus {
				t.Errorf("retry: %d replayed=%v, want %d replayed=%v", retry.Code, got, tt.firstStatus, tt.replayed)
			}
			wantRuns := int32(2)
			if tt.replayed {
				wantRuns = 1
			}
			if hs.runs.Load() != wantRuns {
				t.Errorf("runs %d, want %d", hs.runs.Load(), wantRuns)
			}
		})
	}
}

func TestPanicFreesTheKey(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	ada := uuid.Must(uuid.NewV7())
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic was swallowed")
			}
		}()
		hs.do(ada, "k", order{Amount: 1, Fail: "panic"})
	}()
	if hs.effects() != 0 {
		t.Errorf("effects %d after a panic, want 0", hs.effects())
	}
	// The key was freed, so the retry runs instead of getting 409.
	if rec := hs.do(ada, "k", order{Amount: 1, Status: 201}); rec.Code != 201 || hs.runs.Load() != 2 {
		t.Errorf("retry after the panic: %d, runs %d; want 201 and 2", rec.Code, hs.runs.Load())
	}
}

func TestDuplicateWhileRunningGetsConflict(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	hs.entered, hs.gate = make(chan struct{}, 8), make(chan struct{})
	ada := uuid.Must(uuid.NewV7())
	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- hs.do(ada, "k", order{Amount: 7, Status: 201}) }()
	<-hs.entered
	for range 3 {
		rec := hs.do(ada, "k", order{Amount: 7, Status: 201})
		if rec.Code != 409 || errCode(rec) != "idempotency_in_progress" || rec.Header().Get("Retry-After") != "1" {
			t.Errorf("duplicate in flight: %d %v %s", rec.Code, rec.Header(), rec.Body)
		}
	}
	if rec := hs.do(ada, "k", order{Amount: 8, Status: 201}); rec.Code != 422 {
		t.Errorf("different body in flight: %d, want 422", rec.Code)
	}
	close(hs.gate)
	if rec := <-done; rec.Code != 201 {
		t.Fatalf("first: %d %s", rec.Code, rec.Body)
	}
	hs.entered = nil
	if rec := hs.do(ada, "k", order{Amount: 7, Status: 201}); rec.Code != 201 || rec.Header().Get(ReplayedHeader) != "true" {
		t.Errorf("after: %d %v", rec.Code, rec.Header())
	}
	if hs.runs.Load() != 1 || hs.effects() != 1 {
		t.Errorf("runs %d, effects %d", hs.runs.Load(), hs.effects())
	}
}

func TestConcurrentDuplicatesRunOnce(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	ada := uuid.Must(uuid.NewV7())
	const n = 20
	var (
		wg     sync.WaitGroup
		ready  = make(chan struct{})
		mu     sync.Mutex
		counts = map[int]int{}
		bodies = map[string]bool{}
	)
	for range n {
		wg.Go(func() {
			<-ready
			rec := hs.do(ada, "same", order{Amount: 9, Status: 201})
			mu.Lock()
			defer mu.Unlock()
			counts[rec.Code]++
			if rec.Code == 201 {
				bodies[rec.Body.String()] = true
			}
		})
	}
	close(ready)
	wg.Wait()
	if hs.runs.Load() != 1 || hs.effects() != 1 {
		t.Errorf("runs %d, effects %d; want exactly 1", hs.runs.Load(), hs.effects())
	}
	if counts[201]+counts[409] != n || counts[201] < 1 || len(bodies) != 1 {
		t.Errorf("statuses %v, %d distinct bodies", counts, len(bodies))
	}
}

func TestExpiredAndAbandonedKeys(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	ada := uuid.Must(uuid.NewV7())
	hs.do(ada, "k", order{Amount: 1, Status: 201})
	hs.clock.Advance(retention)
	if rec := hs.do(ada, "k", order{Amount: 2, Status: 201}); rec.Code != 201 || rec.Header().Get(ReplayedHeader) != "" {
		t.Errorf("expired key reused: %d %v", rec.Code, rec.Header())
	}

	// A claim left behind by a process that died mid-request.
	s := &store{db: hs.pool}
	b, _ := json.Marshal(order{Amount: 3, Status: 201})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/transfers", nil)
	now := hs.clock.Now()
	if ok, _, err := s.claim(t.Context(), record{ID: uuid.Must(uuid.NewV7()), UserID: ada, Key: "dead",
		RequestHash: requestHash(req, b), CreatedAt: now, LockedUntil: now.Add(claimLease), ExpiresAt: now.Add(retention)}); !ok || err != nil {
		t.Fatalf("seed claim: %v %v", ok, err)
	}
	if rec := hs.do(ada, "dead", order{Amount: 3, Status: 201}); rec.Code != 409 {
		t.Errorf("live claim: %d, want 409", rec.Code)
	}
	hs.clock.Advance(claimLease)
	if rec := hs.do(ada, "dead", order{Amount: 4, Status: 201}); rec.Code != 422 {
		t.Errorf("abandoned claim, different body: %d, want 422", rec.Code)
	}
	if rec := hs.do(ada, "dead", order{Amount: 3, Status: 201}); rec.Code != 201 || rec.Header().Get(ReplayedHeader) != "" {
		t.Errorf("abandoned claim taken over: %d %v", rec.Code, rec.Header())
	}
}

func TestPurge(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	ada := uuid.Must(uuid.NewV7())
	hs.do(ada, "old", order{Amount: 1, Status: 201})
	hs.clock.Advance(time.Hour)
	hs.do(ada, "new", order{Amount: 1, Status: 201})
	s := &store{db: hs.pool}
	n, err := s.purge(t.Context(), start.Add(retention), 10)
	if err != nil || n != 1 {
		t.Fatalf("purge: %d %v, want 1", n, err)
	}
	if rec := hs.do(ada, "new", order{Amount: 1, Status: 201}); rec.Header().Get(ReplayedHeader) != "true" {
		t.Error("purge removed a live key")
	}
	if rec := hs.do(ada, "old", order{Amount: 2, Status: 201}); rec.Code != 201 || rec.Header().Get(ReplayedHeader) != "" {
		t.Error("purged key still answered")
	}
}

func TestWorkerStopsWithItsContext(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	w := &Worker{store: &store{db: hs.pool}, clock: hs.clock, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx, cancel := context.WithCancel(t.Context())
	errc := make(chan error)
	go func() { errc <- w.Run(ctx) }()
	cancel()
	select {
	case err := <-errc:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not stop")
	}
}
