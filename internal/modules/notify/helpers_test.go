package notify

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/migrations"
	"github.com/osugodbless/paysplit/test/fakes"
)

var (
	start = time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	ada   = uuid.MustParse("0193f0a2-7c1e-7b55-9d2a-0000000000ad")
)

type env struct {
	m      *Module
	pool   *pgxpool.Pool
	clock  *fakes.Clock
	mailer *fakes.Mailer
	users  *fakes.Users
}

func newEnv(t *testing.T) env {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	e := env{pool: pool, clock: fakes.NewClock(start), mailer: &fakes.Mailer{}, users: &fakes.Users{}}
	e.users.Add(ada, "ada@example.com")
	e.m = New(Deps{
		DB: pool, UoW: database.NewUnitOfWork(pool), Clock: e.clock, IDs: uuid.NewV7,
		Users: e.users, Mailer: e.mailer, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return e
}

type outboxRow struct {
	ID            uuid.UUID
	Status        string
	Attempts      int
	NextAttemptAt time.Time
	LastError     *string
	SentAt        *time.Time
}

func (e env) outbox(t *testing.T) []outboxRow {
	t.Helper()
	rows, err := e.pool.Query(t.Context(), `
		SELECT id, status, attempts, next_attempt_at, last_error, sent_at
		FROM notify.email_outbox ORDER BY created_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []outboxRow
	for rows.Next() {
		var r outboxRow
		if err := rows.Scan(&r.ID, &r.Status, &r.Attempts, &r.NextAttemptAt, &r.LastError, &r.SentAt); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func (e env) count(t *testing.T, table string) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
