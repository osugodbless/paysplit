package audit

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/migrations"
	"github.com/osugodbless/paysplit/test/fakes"
)

var now = time.Date(2026, 12, 11, 9, 30, 0, 0, time.FixedZone("WAT", 3600))

func newService(t *testing.T) (*Service, *pgxpool.Pool) {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	m := New(Deps{DB: pool, Clock: fakes.NewClock(now), IDs: fakes.SequentialIDs()})
	return m.service, pool
}

// requestContext returns a context as the HTTP middleware leaves it.
func requestContext(t *testing.T) context.Context {
	t.Helper()
	var ctx context.Context
	h := httpx.Chain(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { ctx = r.Context() }),
		httpx.RequestID, httpx.ClientInfo)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/login", nil)
	req.RemoteAddr = "203.0.113.7:51234"
	req.Header.Set("User-Agent", "PaySplitTest/1.0")
	req.Header.Set(httpx.RequestIDHeader, "req-audit-1")
	h.ServeHTTP(httptest.NewRecorder(), req)
	return ctx
}

func readAll(t *testing.T, pool *pgxpool.Pool) []row {
	t.Helper()
	rows, err := pool.Query(t.Context(), `
		SELECT id, occurred_at, actor_type, actor_id, action, entity_type, entity_id,
		       request_id, ip, user_agent, metadata
		FROM audit.audit_logs ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.ID, &r.OccurredAt, &r.ActorType, &r.ActorID, &r.Action, &r.EntityType,
			&r.EntityID, &r.RequestID, &r.IP, &r.UserAgent, &r.Metadata); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRecordStoresEveryField(t *testing.T) {
	t.Parallel()
	svc, pool := newService(t)
	actor, wallet := uuid.MustParse("0193f0a2-7c1e-7b55-9d2a-3f4e5a6b7c8d"), uuid.MustParse("0193f0a2-7c1e-7b55-9d2a-000000000001")

	err := svc.Record(requestContext(t), contracts.AuditEvent{
		ActorType:  contracts.ActorUser,
		ActorID:    actor,
		Action:     "wallet.created",
		EntityType: "wallet",
		EntityID:   wallet,
		Metadata: map[string]string{
			"name":           "Rent",
			"password":       "hunter2",
			"bvn":            "22222222222",
			"account_number": "0123456789",
		},
	})
	if err != nil {
		t.Fatalf("Record() = %v", err)
	}

	got := readAll(t, pool)
	if len(got) != 1 {
		t.Fatalf("rows = %d, want 1", len(got))
	}
	r := got[0]
	checks := []struct {
		name      string
		got, want any
	}{
		{"id", r.ID.String(), "00000000-0000-0000-0000-000000000001"},
		{"occurred_at", r.OccurredAt.UTC(), now.UTC()},
		{"actor_type", r.ActorType, "user"},
		{"actor_id", *r.ActorID, actor},
		{"action", r.Action, "wallet.created"},
		{"entity_type", *r.EntityType, "wallet"},
		{"entity_id", *r.EntityID, wallet},
		{"request_id", *r.RequestID, "req-audit-1"},
		{"ip", *r.IP, netip.MustParseAddr("203.0.113.7")},
		{"user_agent", *r.UserAgent, "PaySplitTest/1.0"},
		{"metadata name", r.Metadata["name"], "Rent"},
		{"metadata password", r.Metadata["password"], "[REDACTED]"},
		{"metadata bvn", r.Metadata["bvn"], "[REDACTED]"},
		{"metadata account", r.Metadata["account_number"], "******6789"},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
}

// User-entered text with a NUL or invalid UTF-8 (a wallet name) must not
// make the insert fail: PostgreSQL rejects both in jsonb.
func TestRecordCleansHostileMetadata(t *testing.T) {
	t.Parallel()
	svc, pool := newService(t)
	err := svc.Record(t.Context(), contracts.AuditEvent{
		ActorType: contracts.ActorSystem,
		Action:    "jobs.ran",
		Metadata:  map[string]string{"name": "a\x00b", "note": "caf\xe9", "label": "fine ọ̀"},
	})
	if err != nil {
		t.Fatalf("Record() = %v", err)
	}
	md := readAll(t, pool)[0].Metadata
	want := map[string]string{"name": "a\uFFFDb", "note": "caf\uFFFD", "label": "fine ọ̀"}
	for k, v := range want {
		if md[k] != v {
			t.Errorf("metadata[%s] = %q, want %q", k, md[k], v)
		}
	}
}

// Outside a request (a job or webhook worker) and with no entity, the
// optional columns are NULL and metadata is an empty object.
func TestRecordSystemEventOutsideRequest(t *testing.T) {
	t.Parallel()
	svc, pool := newService(t)

	if err := svc.Record(t.Context(), contracts.AuditEvent{ActorType: contracts.ActorSystem, Action: "jobs.retention_ran"}); err != nil {
		t.Fatalf("Record() = %v", err)
	}
	r := readAll(t, pool)[0]
	if r.ActorID != nil || r.EntityType != nil || r.EntityID != nil || r.RequestID != nil || r.IP != nil || r.UserAgent != nil {
		t.Errorf("optional columns not NULL: %+v", r)
	}
	if r.Metadata == nil || len(r.Metadata) != 0 {
		t.Errorf("metadata = %v, want an empty object", r.Metadata)
	}
}

// A failed sign-in has no known actor yet.
func TestRecordAnonymousAttempt(t *testing.T) {
	t.Parallel()
	svc, pool := newService(t)
	if err := svc.Record(requestContext(t), contracts.AuditEvent{ActorType: contracts.ActorAnonymous, Action: "admin.login_failed"}); err != nil {
		t.Fatalf("Record() = %v", err)
	}
	if r := readAll(t, pool)[0]; r.ActorType != "anonymous" || r.ActorID != nil || *r.RequestID != "req-audit-1" {
		t.Errorf("row = %+v", r)
	}
}

func TestRecordRejectsInvalidEvents(t *testing.T) {
	t.Parallel()
	id := uuid.MustParse("0193f0a2-7c1e-7b55-9d2a-3f4e5a6b7c8d")
	ok := contracts.AuditEvent{ActorType: contracts.ActorUser, ActorID: id, Action: "wallet.created"}
	with := func(f func(*contracts.AuditEvent)) contracts.AuditEvent { e := ok; f(&e); return e }
	many := map[string]string{}
	for i := range maxMetadataKeys + 1 {
		many[strings.Repeat("k", i+1)] = "v"
	}
	tests := []struct {
		name  string
		event contracts.AuditEvent
		want  error
	}{
		{"unknown actor type", with(func(e *contracts.AuditEvent) { e.ActorType = "robot" }), errActorType},
		{"empty actor type", with(func(e *contracts.AuditEvent) { e.ActorType = "" }), errActorType},
		{"system with an actor id", with(func(e *contracts.AuditEvent) { e.ActorType = contracts.ActorSystem }), errActorIDSet},
		{"anonymous with an actor id", with(func(e *contracts.AuditEvent) { e.ActorType = contracts.ActorAnonymous }), errActorIDSet},
		{"user without an actor id", with(func(e *contracts.AuditEvent) { e.ActorID = uuid.Nil }), errActorIDMissing},
		{"admin without an actor id", with(func(e *contracts.AuditEvent) { e.ActorType, e.ActorID = contracts.ActorAdmin, uuid.Nil }), errActorIDMissing},
		{"action without module", with(func(e *contracts.AuditEvent) { e.Action = "created" }), errAction},
		{"action upper case", with(func(e *contracts.AuditEvent) { e.Action = "Wallet.Created" }), errAction},
		{"action with spaces", with(func(e *contracts.AuditEvent) { e.Action = "wallet.created now" }), errAction},
		{"action too long", with(func(e *contracts.AuditEvent) { e.Action = "wallet." + strings.Repeat("a", 100) }), errAction},
		{"entity type without id", with(func(e *contracts.AuditEvent) { e.EntityType = "wallet" }), errEntityPair},
		{"entity id without type", with(func(e *contracts.AuditEvent) { e.EntityID = id }), errEntityPair},
		{"entity type bad", with(func(e *contracts.AuditEvent) { e.EntityType, e.EntityID = "Wallet!", id }), errEntityType},
		{"entity type too long", with(func(e *contracts.AuditEvent) { e.EntityType, e.EntityID = strings.Repeat("w", 51), id }), errEntityType},
		{"too many metadata keys", with(func(e *contracts.AuditEvent) { e.Metadata = many }), errMetadataCount},
		{"empty metadata key", with(func(e *contracts.AuditEvent) { e.Metadata = map[string]string{"": "v"} }), errMetadataKey},
		{"metadata key not snake case", with(func(e *contracts.AuditEvent) { e.Metadata = map[string]string{"walletName": "v"} }), errMetadataKey},
		{"metadata key with NUL", with(func(e *contracts.AuditEvent) { e.Metadata = map[string]string{"name\x00": "v"} }), errMetadataKey},
		{"metadata key too long", with(func(e *contracts.AuditEvent) {
			e.Metadata = map[string]string{strings.Repeat("k", maxMetadataKeyLen+1): "v"}
		}), errMetadataKey},
		{"metadata value too long", with(func(e *contracts.AuditEvent) {
			e.Metadata = map[string]string{"note": strings.Repeat("x", maxMetadataValueLen+1)}
		}), errMetadataValue},
	}
	// Validation must reject these in Go, before any database call: the
	// tripwire fails the test if the store is reached.
	svc := New(Deps{DB: tripwire{t}, Clock: fakes.NewClock(now), IDs: fakes.SequentialIDs()}).service
	for _, tt := range tests {
		if err := svc.Record(t.Context(), tt.event); !errors.Is(err, tt.want) {
			t.Errorf("%s: Record() = %v, want %v", tt.name, err, tt.want)
		}
	}

	real, pool := newService(t)
	if err := real.Record(t.Context(), ok); err != nil {
		t.Errorf("the valid base event failed: %v", err)
	}
	if n := len(readAll(t, pool)); n != 1 {
		t.Errorf("rows = %d, want 1", n)
	}
}

// tripwire is a database.Querier that fails the test on any call.
type tripwire struct{ t *testing.T }

func (w tripwire) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	w.t.Error("an invalid event reached the database")
	return pgconn.CommandTag{}, errors.New("tripwire")
}

func (w tripwire) Query(context.Context, string, ...any) (pgx.Rows, error) {
	w.t.Error("an invalid event reached the database")
	return nil, errors.New("tripwire")
}

func (w tripwire) QueryRow(context.Context, string, ...any) pgx.Row {
	w.t.Error("an invalid event reached the database")
	return nil
}

func TestRecordIDFailureWritesNothing(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, migrations.FS)
	boom := errors.New("entropy exhausted")
	m := New(Deps{DB: pool, Clock: fakes.NewClock(now), IDs: fakes.FailingIDs(boom)})

	err := m.Auditor().Record(t.Context(), contracts.AuditEvent{ActorType: contracts.ActorSystem, Action: "jobs.ran"})
	if !errors.Is(err, boom) {
		t.Errorf("Record() = %v, want %v", err, boom)
	}
	if n := len(readAll(t, pool)); n != 0 {
		t.Errorf("wrote %d rows", n)
	}
}

// The audit row commits or rolls back with the action it records.
func TestRecordJoinsTheUnitOfWork(t *testing.T) {
	t.Parallel()
	svc, pool := newService(t)
	uow := database.NewUnitOfWork(pool)
	event := contracts.AuditEvent{ActorType: contracts.ActorSystem, Action: "jobs.ran"}
	actionFailed := errors.New("the audited action failed")

	err := uow.Do(t.Context(), func(ctx context.Context) error {
		if err := svc.Record(ctx, event); err != nil {
			return err
		}
		return actionFailed
	})
	if !errors.Is(err, actionFailed) {
		t.Fatalf("Do() = %v", err)
	}
	if n := len(readAll(t, pool)); n != 0 {
		t.Fatalf("rolled-back action left %d audit rows", n)
	}

	if err := uow.Do(t.Context(), func(ctx context.Context) error { return svc.Record(ctx, event) }); err != nil {
		t.Fatal(err)
	}
	if n := len(readAll(t, pool)); n != 1 {
		t.Errorf("committed action left %d audit rows, want 1", n)
	}
}

func TestAuditLogIsAppendOnly(t *testing.T) {
	t.Parallel()
	svc, pool := newService(t)
	if err := svc.Record(t.Context(), contracts.AuditEvent{ActorType: contracts.ActorSystem, Action: "jobs.ran"}); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`UPDATE audit.audit_logs SET action = 'jobs.forged'`,
		`DELETE FROM audit.audit_logs`,
		`TRUNCATE audit.audit_logs`,
	} {
		_, err := pool.Exec(t.Context(), sql)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != pgerrcode.RestrictViolation {
			t.Errorf("%s: err = %v, want restrict_violation", sql, err)
		}
	}
	if r := readAll(t, pool); len(r) != 1 || r[0].Action != "jobs.ran" {
		t.Errorf("log changed: %+v", r)
	}
}

// The table's own checks hold even for a writer that skips Record. Each
// case must fail for the reason named, not for some other one.
func TestAuditLogTableConstraints(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, migrations.FS)
	const (
		id    = "'0193f0a2-7c1e-7b55-9d2a-00000000aaaa'"
		actor = "'0193f0a2-7c1e-7b55-9d2a-00000000bbbb'"
		cols  = "INSERT INTO audit.audit_logs (id, occurred_at, actor_type, action"
	)
	tests := []struct {
		name, sql, code, constraint string
	}{
		{"system with actor id", cols + ", actor_id) VALUES (" + id + ", now(), 'system', 'jobs.ran', " + actor + ")", pgerrcode.CheckViolation, "audit_logs_actor_id_matches_type"},
		{"anonymous with actor id", cols + ", actor_id) VALUES (" + id + ", now(), 'anonymous', 'auth.login_failed', " + actor + ")", pgerrcode.CheckViolation, "audit_logs_actor_id_matches_type"},
		{"user without actor id", cols + ") VALUES (" + id + ", now(), 'user', 'wallet.created')", pgerrcode.CheckViolation, "audit_logs_actor_id_matches_type"},
		{"admin without actor id", cols + ") VALUES (" + id + ", now(), 'admin', 'admin.settings_changed')", pgerrcode.CheckViolation, "audit_logs_actor_id_matches_type"},
		{"unknown actor type", cols + ", actor_id) VALUES (" + id + ", now(), 'robot', 'jobs.ran', " + actor + ")", pgerrcode.CheckViolation, "audit_logs_actor_type_check"},
		{"bad action", cols + ") VALUES (" + id + ", now(), 'system', 'ran')", pgerrcode.CheckViolation, "audit_logs_action_check"},
		{"half an entity", cols + ", entity_type) VALUES (" + id + ", now(), 'system', 'jobs.ran', 'wallet')", pgerrcode.CheckViolation, "audit_logs_entity_pair"},
		{"metadata not an object", cols + ", metadata) VALUES (" + id + ", now(), 'system', 'jobs.ran', '[]')", pgerrcode.CheckViolation, "audit_logs_metadata_check"},
		{"no id default", "INSERT INTO audit.audit_logs (occurred_at, actor_type, action) VALUES (now(), 'system', 'jobs.ran')", pgerrcode.NotNullViolation, ""},
		{"no time default", "INSERT INTO audit.audit_logs (id, actor_type, action) VALUES (" + id + ", 'system', 'jobs.ran')", pgerrcode.NotNullViolation, ""},
	}
	for _, tt := range tests {
		_, err := pool.Exec(t.Context(), tt.sql)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != tt.code || pgErr.ConstraintName != tt.constraint {
			t.Errorf("%s: err = %v, want %s on %q", tt.name, err, tt.code, tt.constraint)
		}
	}
}
