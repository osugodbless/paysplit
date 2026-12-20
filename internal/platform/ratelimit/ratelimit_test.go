package ratelimit

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/test/fakes"
)

var start = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

func newLimiter(t *testing.T, rule Rule) (*Limiter, *fakes.Clock) {
	t.Helper()
	clock := fakes.NewClock(start)
	l, err := New(rule, clock)
	if err != nil {
		t.Fatal(err)
	}
	return l, clock
}

func TestAllow(t *testing.T) {
	t.Parallel()
	type step struct {
		advance time.Duration
		key     string
		ok      bool
		wait    time.Duration
	}
	tests := []struct {
		name  string
		rule  Rule
		steps []step
	}{
		{"burst then wait", Rule{Burst: 2, Every: time.Minute}, []step{
			{0, "a", true, 0}, {0, "a", true, 0}, {0, "a", false, time.Minute},
			{30 * time.Second, "a", false, 30 * time.Second},
			{30 * time.Second, "a", true, 0}, {0, "a", false, time.Minute},
		}},
		{"keys are independent", Rule{Burst: 1, Every: time.Hour}, []step{
			{0, "a", true, 0}, {0, "b", true, 0}, {0, "a", false, time.Hour}, {0, "", true, 0},
		}},
		{"refill stops at the burst", Rule{Burst: 2, Every: time.Second}, []step{
			{0, "a", true, 0}, {time.Hour, "a", true, 0}, {0, "a", true, 0}, {0, "a", false, time.Second},
		}},
		{"denied requests take nothing", Rule{Burst: 1, Every: 10 * time.Second}, []step{
			{0, "a", true, 0}, {0, "a", false, 10 * time.Second}, {0, "a", false, 10 * time.Second},
			{10 * time.Second, "a", true, 0},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			l, clock := newLimiter(t, tt.rule)
			for i, s := range tt.steps {
				clock.Advance(s.advance)
				if ok, wait := l.Allow(s.key); ok != s.ok || wait != s.wait {
					t.Errorf("step %d (%q): %v, %v; want %v, %v", i, s.key, ok, wait, s.ok, s.wait)
				}
			}
		})
	}
}

func TestNewRejectsBadRules(t *testing.T) {
	t.Parallel()
	for _, r := range []Rule{{0, time.Second}, {1, 0}, {-1, time.Second}, {1, -time.Second}} {
		if _, err := New(r, fakes.NewClock(start)); err == nil {
			t.Errorf("New(%+v) = nil error", r)
		}
	}
}

func TestSweepDropsOnlyFullBuckets(t *testing.T) {
	t.Parallel()
	l, clock := newLimiter(t, Rule{Burst: 1, Every: time.Minute})
	for i := range sweepAt {
		l.Allow(strconv.Itoa(i))
	}
	clock.Advance(time.Minute)
	l.Allow("busy") // new key past the threshold: sweeps everything refilled
	if l.Len() != 1 {
		t.Fatalf("after sweep: %d keys, want 1", l.Len())
	}
	if ok, _ := l.Allow("busy"); ok {
		t.Error("the sweep forgot a bucket that was still empty")
	}
}

func TestAllowConcurrent(t *testing.T) {
	t.Parallel()
	l, _ := newLimiter(t, Rule{Burst: 50, Every: time.Hour})
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		allowed int
	)
	for range 200 {
		wg.Go(func() {
			if ok, _ := l.Allow("k"); ok {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if allowed != 50 {
		t.Errorf("allowed %d, want exactly the burst of 50", allowed)
	}
}

// serve runs the middleware around a handler that echoes the body it got.
func serve(t *testing.T, routes ...Route) (func(method, path, ip, body string) *httptest.ResponseRecorder, *fakes.Clock) {
	t.Helper()
	clock := fakes.NewClock(start)
	mw, err := Middleware(httpx.NewResponder(slog.New(slog.NewTextHandler(io.Discard, nil))), clock, routes...)
	if err != nil {
		t.Fatal(err)
	}
	h := httpx.Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_, _ = w.Write(b)
	}), httpx.ClientInfo(0), mw)
	return func(method, path, ip, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		req.RemoteAddr = ip + ":1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}, clock
}

func TestMiddleware(t *testing.T) {
	t.Parallel()
	do, clock := serve(t, Route{
		Pattern: "POST /v1/auth/login",
		PerIP:   Rule{Burst: 3, Every: time.Minute}, PerEmail: Rule{Burst: 2, Every: 10 * time.Minute},
	})
	ada := `{"email":"ada@example.com","password":"x"}`
	if rec := do("POST", "/v1/auth/login", "10.0.0.1", ada); rec.Code != 200 || rec.Body.String() != ada {
		t.Fatalf("first: %d %q, want the body passed through", rec.Code, rec.Body)
	}
	// The same email from another IP and in another case shares one bucket.
	do("POST", "/v1/auth/login", "10.0.0.2", `{"email":" ADA@example.com "}`)
	rec := do("POST", "/v1/auth/login", "10.0.0.3", ada)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "600" {
		t.Fatalf("third for the email: %d %v", rec.Code, rec.Header())
	}
	var env struct {
		Error struct{ Code string } `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Error.Code != "too_many_requests" {
		t.Errorf("body = %s", rec.Body)
	}
	// One IP is limited across emails.
	for i, want := range []int{200, 200, 429} {
		if rec := do("POST", "/v1/auth/login", "10.0.0.1", `{"email":"u`+strconv.Itoa(i)+`@example.com"}`); rec.Code != want {
			t.Errorf("ip request %d: %d, want %d", i, rec.Code, want)
		}
	}
	// Bodies without an email are limited by IP only.
	if rec := do("POST", "/v1/auth/login", "10.0.0.9", "not json"); rec.Code != 200 || rec.Body.String() != "not json" {
		t.Errorf("non-JSON body: %d %q", rec.Code, rec.Body)
	}
	// Other routes and methods are untouched.
	for range 10 {
		if rec := do("POST", "/v1/auth/refresh", "10.0.0.1", ada); rec.Code != 200 {
			t.Fatalf("unlimited route: %d", rec.Code)
		}
		if rec := do("GET", "/v1/auth/login", "10.0.0.1", ""); rec.Code != 200 {
			t.Fatalf("other method: %d", rec.Code)
		}
	}
	clock.Advance(10 * time.Minute)
	if rec := do("POST", "/v1/auth/login", "10.0.0.4", ada); rec.Code != 200 {
		t.Errorf("after the wait: %d", rec.Code)
	}
}

func TestMiddlewareLargeBodyStillReachesTheHandler(t *testing.T) {
	t.Parallel()
	do, _ := serve(t, Route{Pattern: "POST /x", PerIP: Rule{Burst: 5, Every: time.Second}, PerEmail: Rule{Burst: 1, Every: time.Hour}})
	big := strings.Repeat("a", httpx.MaxBodyBytes+10)
	if rec := do("POST", "/x", "10.0.0.1", big); rec.Code != 200 || rec.Body.Len() != len(big) {
		t.Errorf("large body: %d, %d bytes", rec.Code, rec.Body.Len())
	}
}

func TestMiddlewareRejectsBadRules(t *testing.T) {
	t.Parallel()
	res := httpx.NewResponder(slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, rt := range []Route{
		{Pattern: "POST /a", PerIP: Rule{}},
		{Pattern: "POST /a", PerIP: Rule{Burst: 1, Every: time.Second}, PerEmail: Rule{Burst: 1}},
	} {
		if _, err := Middleware(res, fakes.NewClock(start), rt); err == nil {
			t.Errorf("Middleware(%+v) = nil error", rt)
		}
	}
}
