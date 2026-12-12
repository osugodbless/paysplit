package kyc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/migrations"
	"github.com/osugodbless/paysplit/test/fakes"
)

const (
	bvnAda  = "22222222222"
	ninAda  = "70123456789"
	unknown = "11111111111"
)

// fakeProvider answers by number: a match for Ada Lovelace, not found for
// unknown, and an error set in fail.
type fakeProvider struct {
	mu     sync.Mutex
	claims []contracts.IdentityClaim
	calls  atomic.Int32
	fail   error
	// gate, when set, holds every call until release.
	gate    chan struct{}
	release func()
}

// hold makes calls wait until release, which cleanup also calls so no
// goroutine is left blocked when a test fails early.
func (p *fakeProvider) hold(t *testing.T) {
	p.gate = make(chan struct{})
	p.release = sync.OnceFunc(func() { close(p.gate) })
	t.Cleanup(p.release)
}

func (p *fakeProvider) VerifyIdentity(_ context.Context, c contracts.IdentityClaim) (contracts.IdentityMatch, error) {
	p.calls.Add(1)
	if p.gate != nil {
		<-p.gate
	}
	p.mu.Lock()
	p.claims = append(p.claims, c)
	fail := p.fail
	p.mu.Unlock()
	switch {
	case fail != nil:
		return contracts.IdentityMatch{}, fail
	case c.Identifier == unknown:
		return contracts.IdentityMatch{}, contracts.ErrIdentityNotFound
	}
	return contracts.IdentityMatch{FirstName: c.FirstName == "Ada", LastName: c.LastName == "Lovelace"}, nil
}

type profiles struct {
	mu sync.Mutex
	by map[uuid.UUID]contracts.User
}

func (p *profiles) Profile(_ context.Context, pr contracts.Principal) (*contracts.Profile, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	u, ok := p.by[pr.UserID]
	if !ok {
		return nil, contracts.ErrUserNotFound
	}
	return &contracts.Profile{User: u}, nil
}

func (p *profiles) set(id uuid.UUID, first, last, country string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.by[id] = contracts.User{ID: id, FirstName: first, LastName: last, Country: country}
}

type idEnv struct {
	*env
	provider *fakeProvider
	profiles *profiles
	logs     *bytes.Buffer
	dsn      string
	bodies   []string
	mu       sync.Mutex
}

func newIdentityEnv(t *testing.T, requireLiveness bool, hashKey []byte) *idEnv {
	t.Helper()
	pool, dsn := dbtest.NewWithURL(t, migrations.FS)
	e := &idEnv{dsn: dsn, env: &env{t: t, auditor: &fakes.Auditor{}, notifier: &fakes.Notifier{}, clock: fakes.NewClock(t0), pool: pool},
		provider: &fakeProvider{}, profiles: &profiles{by: map[uuid.UUID]contracts.User{}}, logs: &bytes.Buffer{}}
	log := slog.New(slog.NewTextHandler(&lockedWriter{w: e.logs}, nil))
	m := New(Deps{DB: pool, UoW: database.NewUnitOfWork(pool), Auditor: e.auditor, Notifier: e.notifier, Clock: e.clock, Verifier: verifier{},
		Responder: httpx.NewResponder(log), RequireLiveness: requireLiveness,
		Identity: NewRouter(map[string]contracts.VerificationProvider{"NG": e.provider}), Profiles: e.profiles,
		IdentityHashKey: hashKey, IDs: uuid.NewV7})
	e.svc = m.service
	e.mux = http.NewServeMux()
	m.RegisterRoutes(e.mux)
	return e
}

type lockedWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

func (l *lockedWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(b)
}

var testKey = bytes.Repeat([]byte{7}, 32)

func (e *idEnv) user(first, last, country string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	e.profiles.set(id, first, last, country)
	return id
}

type reply struct {
	Code   int
	Error  string
	Fields map[string]string
	Data   map[string]json.RawMessage
}

func (e *idEnv) submit(user uuid.UUID, body string) reply {
	e.t.Helper()
	req := httptest.NewRequestWithContext(e.t.Context(), http.MethodPost, "/v1/kyc/identity", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+user.String())
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	e.mu.Lock()
	e.bodies = append(e.bodies, rec.Body.String())
	e.mu.Unlock()
	var out struct {
		Data  map[string]json.RawMessage `json:"data"`
		Error struct {
			Code   string            `json:"code"`
			Fields map[string]string `json:"fields"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return reply{Code: rec.Code, Error: out.Error.Code, Fields: out.Error.Fields, Data: out.Data}
}

func (e *idEnv) bvn(user uuid.UUID, number string) reply {
	return e.submit(user, fmt.Sprintf(`{"method": "bvn", "number": %q}`, number))
}

func str(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

func (e *idEnv) attempts(user uuid.UUID) []string {
	e.t.Helper()
	rows, err := e.pool.Query(e.t.Context(),
		`SELECT outcome FROM kyc.identity_attempts WHERE user_id = $1 ORDER BY created_at, id`, user)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var o string
		if err := rows.Scan(&o); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func TestIdentitySubmission(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		first, number   string
		method          string
		requireLiveness bool
		status          string
		next            string
		reason          string
		outcome         string
	}{
		{"match approves", "Ada", bvnAda, "bvn", false, "approved", "null", "", "matched"},
		{"match moves on to liveness", "Ada", bvnAda, "bvn", true, "in_progress", "complete_liveness", "", "matched"},
		{"nin match", "Ada", ninAda, "nin", false, "approved", "null", "", "matched"},
		{"name mismatch", "Grace", bvnAda, "bvn", false, "action_required", "retry_identity", "doesn't match this BVN", "mismatch"},
		{"unknown number", "Ada", unknown, "nin", false, "action_required", "retry_identity", "couldn't find this NIN", "not_found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newIdentityEnv(t, tt.requireLiveness, testKey)
			u := e.user(tt.first, "Lovelace", "NG")
			r := e.submit(u, fmt.Sprintf(`{"method": %q, "number": %q}`, strings.ToUpper(tt.method), " "+tt.number+" "))
			if r.Code != http.StatusOK {
				t.Fatalf("%d %s", r.Code, r.Error)
			}
			next := string(r.Data["next_step"])
			if next != "null" {
				var ns contracts.KYCNextStep
				_ = json.Unmarshal(r.Data["next_step"], &ns)
				next = ns.Code
			}
			if got := str(r.Data["status"]); got != tt.status || next != tt.next ||
				!strings.Contains(str(r.Data["reason"]), tt.reason) || str(r.Data["identifier"]) != "*******"+tt.number[7:] ||
				str(r.Data["method"]) != tt.method {
				t.Errorf("status %s next %s reason %q identifier %s", got, next, str(r.Data["reason"]), r.Data["identifier"])
			}
			if got := e.attempts(u); len(got) != 1 || got[0] != tt.outcome {
				t.Errorf("attempts %v", got)
			}
			c := e.provider.claims[0]
			if c.Method != tt.method || c.Identifier != tt.number || c.FirstName != tt.first || c.LastName != "Lovelace" {
				t.Errorf("claim %+v", c)
			}
			ev := e.auditor.Events()
			last := ev[len(ev)-1]
			if last.Action != "kyc.identity_submitted" || last.ActorID != u || last.Metadata["outcome"] != tt.outcome ||
				last.Metadata["to"] != tt.status {
				t.Errorf("audit %+v", last)
			}
		})
	}
}

func TestFixingTheNameThenRetryingApproves(t *testing.T) {
	t.Parallel()
	e := newIdentityEnv(t, false, testKey)
	u := e.user("Grace", "Lovelace", "NG")
	if r := e.bvn(u, bvnAda); str(r.Data["status"]) != "action_required" {
		t.Fatalf("%+v", r)
	}
	e.profiles.set(u, "Ada", "Lovelace", "NG")
	if r := e.bvn(u, bvnAda); str(r.Data["status"]) != "approved" || str(r.Data["reason"]) != "" {
		t.Fatalf("%+v", r)
	}
	if r := e.bvn(u, bvnAda); r.Code != http.StatusConflict || r.Error != "kyc_transition_not_allowed" {
		t.Errorf("after approval: %+v", r)
	}
	if e.provider.calls.Load() != 2 {
		t.Errorf("%d provider calls", e.provider.calls.Load())
	}
}

func TestOneIdentityOneAccount(t *testing.T) {
	t.Parallel()
	e := newIdentityEnv(t, false, testKey)
	a, b := e.user("Ada", "Lovelace", "NG"), e.user("Ada", "Lovelace", "NG")
	if r := e.bvn(a, bvnAda); str(r.Data["status"]) != "approved" {
		t.Fatalf("%+v", r)
	}
	calls := e.provider.calls.Load()
	if r := e.bvn(b, bvnAda); r.Code != http.StatusConflict || r.Error != "identity_in_use" {
		t.Errorf("same BVN on a second account: %+v", r)
	}
	if e.provider.calls.Load() != calls {
		t.Error("the provider was asked about an identity already in use")
	}
	if r := e.submit(b, `{"method": "nin", "number": "`+bvnAda+`"}`); str(r.Data["status"]) != "approved" {
		t.Errorf("a NIN with the same digits is a different identity: %+v", r)
	}
	// A failed check reserves nothing.
	c, d := e.user("Grace", "Hopper", "NG"), e.user("Ada", "Lovelace", "NG")
	e.bvn(c, ninAda)
	if r := e.bvn(d, ninAda); str(r.Data["status"]) != "approved" {
		t.Errorf("an identity that failed elsewhere: %+v", r)
	}
}

func TestTwoAccountsRacingForOneIdentity(t *testing.T) {
	t.Parallel()
	e := newIdentityEnv(t, false, testKey)
	e.provider.hold(t)
	a, b := e.user("Ada", "Lovelace", "NG"), e.user("Ada", "Lovelace", "NG")
	var wg sync.WaitGroup
	got := make([]reply, 2)
	for i, u := range []uuid.UUID{a, b} {
		wg.Go(func() { got[i] = e.bvn(u, bvnAda) })
	}
	if !waitFor(2*time.Second, func() bool { return e.provider.calls.Load() == 2 }) {
		t.Error("both checks should reach the provider")
	}
	e.provider.release()
	wg.Wait()
	codes := []string{str(got[0].Data["status"]) + got[0].Error, str(got[1].Data["status"]) + got[1].Error}
	if want := map[string]bool{"approved": true, "identity_in_use": true}; codes[0] == codes[1] || !want[codes[0]] || !want[codes[1]] {
		t.Errorf("results %v", codes)
	}
	var n int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM kyc.profiles WHERE identity_hash IS NOT NULL`).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d verified profiles, %v", n, err)
	}
}

func TestRetryLimit(t *testing.T) {
	t.Parallel()
	e := newIdentityEnv(t, false, testKey)
	u := e.user("Grace", "Hopper", "NG")
	e.provider.fail = contracts.ErrVerificationUnavailable
	for range 3 {
		if r := e.bvn(u, bvnAda); r.Error != "verification_unavailable" {
			t.Fatalf("%+v", r)
		}
	}
	e.provider.fail = nil
	for i := range maxAttempts {
		e.clock.Advance(time.Minute)
		if r := e.bvn(u, bvnAda); str(r.Data["status"]) != "action_required" {
			t.Fatalf("attempt %d: %+v", i+1, r)
		}
	}
	calls := e.provider.calls.Load()
	e.profiles.set(u, "Ada", "Lovelace", "NG")
	if r := e.bvn(u, bvnAda); r.Code != http.StatusUnprocessableEntity || r.Error != "kyc_attempts_exceeded" {
		t.Fatalf("over the limit: %+v", r)
	}
	if e.provider.calls.Load() != calls {
		t.Error("the provider was asked over the limit")
	}
	e.clock.Advance(attemptWindow - 4*time.Minute)
	if r := e.bvn(u, bvnAda); str(r.Data["status"]) != "approved" {
		t.Errorf("once the oldest attempt is a day old: %+v", r)
	}
}

// waitFor polls cond until it holds or d passes.
func waitFor(d time.Duration, cond func() bool) bool {
	for deadline := time.Now().Add(d); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return true
		}
	}
	return cond()
}

func TestConcurrentSubmissionsStayWithinTheLimit(t *testing.T) {
	t.Parallel()
	e := newIdentityEnv(t, false, testKey)
	u := e.user("Grace", "Hopper", "NG")
	for range maxAttempts - 1 {
		e.bvn(u, bvnAda)
	}
	// Hold the user's lock on a connection outside the pool, so the
	// submissions queue up on it together and the pool stays free for them.
	conn, err := pgx.Connect(t.Context(), e.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	tx, err := conn.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), `SELECT pg_advisory_xact_lock(hashtextextended('kyc:' || $1::text, 0))`, u); err != nil {
		t.Fatal(err)
	}
	e.provider.hold(t)
	var wg sync.WaitGroup
	var over atomic.Int32
	for range 4 {
		wg.Go(func() {
			r := e.bvn(u, bvnAda)
			if r.Error == "kyc_attempts_exceeded" {
				over.Add(1)
			}
		})
	}
	waitFor(2*time.Second, func() bool {
		var waiting int
		_ = tx.QueryRow(t.Context(), `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted`).Scan(&waiting)
		return waiting >= 3 || e.provider.calls.Load() > maxAttempts-1
	})
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitFor(2*time.Second, func() bool { return over.Load() == 3 || e.provider.calls.Load() > maxAttempts })
	e.provider.release()
	wg.Wait()
	if e.provider.calls.Load() != maxAttempts || len(e.attempts(u)) != maxAttempts || over.Load() != 3 {
		t.Errorf("%d provider calls, %d attempts, %d refused", e.provider.calls.Load(), len(e.attempts(u)), over.Load())
	}
}

func TestSubmissionsRefusedBeforeTheProvider(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		country string
		key     []byte
		body    string
		code    int
		err     string
		fields  []string
	}{
		{"bad method and number", "NG", testKey, `{"method": "passport", "number": "123"}`, 400, "invalid_input", []string{"method", "number"}},
		{"letters", "NG", testKey, `{"method": "bvn", "number": "2222222222a"}`, 400, "invalid_input", []string{"number"}},
		{"12 digits", "NG", testKey, `{"method": "nin", "number": "222222222222"}`, 400, "invalid_input", []string{"number"}},
		{"unknown field", "NG", testKey, `{"method": "bvn", "number": "` + bvnAda + `", "bvn": "1"}`, 400, "malformed_body", nil},
		{"no country", "", testKey, `{"method": "bvn", "number": "` + bvnAda + `"}`, 422, "profile_incomplete", nil},
		{"unsupported country", "GH", testKey, `{"method": "bvn", "number": "` + bvnAda + `"}`, 422, "unsupported_country", nil},
		{"no hash key", "NG", nil, `{"method": "bvn", "number": "` + bvnAda + `"}`, 422, "verification_unavailable", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newIdentityEnv(t, false, tt.key)
			u := e.user("Ada", "Lovelace", tt.country)
			r := e.submit(u, tt.body)
			if r.Code != tt.code || r.Error != tt.err {
				t.Fatalf("%+v", r)
			}
			for _, f := range tt.fields {
				if r.Fields[f] == "" {
					t.Errorf("no %s field error: %v", f, r.Fields)
				}
			}
			if e.provider.calls.Load() != 0 {
				t.Error("the provider was asked")
			}
			if _, st := e.status(u); str(st["status"]) != "not_started" {
				t.Errorf("status moved to %s", st["status"])
			}
		})
	}
}

// cancelOnAnswer cancels the request's context once the provider answers,
// as a client giving up mid-check would.
type cancelOnAnswer struct {
	contracts.VerificationProvider
	cancel context.CancelFunc
}

func (c cancelOnAnswer) VerifyIdentity(ctx context.Context, cl contracts.IdentityClaim) (contracts.IdentityMatch, error) {
	m, err := c.VerificationProvider.VerifyIdentity(ctx, cl)
	c.cancel()
	return m, err
}

func TestAnAnswerIsRecordedWhenTheClientGoesAway(t *testing.T) {
	t.Parallel()
	e := newIdentityEnv(t, false, testKey)
	u := e.user("Ada", "Lovelace", "NG")
	ctx, cancel := context.WithCancel(t.Context())
	e.svc.identity = NewRouter(map[string]contracts.VerificationProvider{"NG": cancelOnAnswer{e.provider, cancel}})
	if _, err := e.svc.SubmitIdentity(ctx, contracts.Principal{UserID: u},
		contracts.KYCIdentityRequest{Method: "bvn", Number: bvnAda}); err != nil {
		t.Fatal(err)
	}
	if got := e.attempts(u); len(got) != 1 || got[0] != "matched" {
		t.Errorf("attempts %v", got)
	}
	if _, st := e.status(u); str(st["status"]) != "approved" {
		t.Errorf("status %s", st["status"])
	}
}

func TestIdentityNeedsAuth(t *testing.T) {
	t.Parallel()
	e := newIdentityEnv(t, false, testKey)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/kyc/identity", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("%d", rec.Code)
	}
}

// TestNoFullIdentifierIsKept runs every path and looks for the full number
// in responses, logs, audit records and the database.
func TestNoFullIdentifierIsKept(t *testing.T) {
	t.Parallel()
	e := newIdentityEnv(t, false, testKey)
	a, b, c := e.user("Ada", "Lovelace", "NG"), e.user("Grace", "Hopper", "NG"), e.user("Ada", "Lovelace", "NG")
	e.bvn(b, bvnAda)
	e.bvn(b, unknown)
	e.provider.fail = fmt.Errorf("lookup %s: connection reset", ninAda)
	if r := e.submit(a, `{"method": "nin", "number": "`+ninAda+`"}`); r.Code != http.StatusInternalServerError {
		t.Fatalf("fakeProvider failure: %+v", r)
	}
	e.provider.fail = nil
	e.bvn(a, bvnAda)
	e.bvn(c, bvnAda)

	audit, _ := json.Marshal(e.auditor.Events())
	var dump string
	if err := e.pool.QueryRow(t.Context(), `
		SELECT (SELECT coalesce(json_agg(p), '[]')::text FROM kyc.profiles p) ||
		       (SELECT coalesce(json_agg(a), '[]')::text FROM kyc.identity_attempts a)`).Scan(&dump); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.logs.String(), "*******6789") {
		t.Error("the fakeProvider failure was not logged")
	}
	for where, text := range map[string]string{"responses": strings.Join(e.bodies, "\n"), "logs": e.logs.String(),
		"audit": string(audit), "database": dump} {
		for _, n := range []string{bvnAda, ninAda, unknown} {
			if strings.Contains(text, n) {
				t.Errorf("%s holds %s", where, n)
			}
		}
	}
}

func TestRedacted(t *testing.T) {
	t.Parallel()
	err := redacted{fmt.Errorf("get %s: %w", ninAda, context.DeadlineExceeded), ninAda}
	if err.Error() != "get *******6789: context deadline exceeded" || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%v", err)
	}
}
