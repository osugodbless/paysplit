package audit

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/migrations"
)

// Database errors reach callers as contracts kinds, never as pgx types.
func TestInsertMapsDatabaseErrors(t *testing.T) {
	t.Parallel()
	s := &store{db: dbtest.New(t, migrations.FS)}
	base := row{
		ID:         uuid.MustParse("0193f0a2-7c1e-7b55-9d2a-00000000aaaa"),
		OccurredAt: time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC),
		ActorType:  "system",
		Action:     "jobs.ran",
		Metadata:   map[string]string{},
	}
	if err := s.insert(t.Context(), base); err != nil {
		t.Fatal(err)
	}
	badAction := base
	badAction.ID = uuid.MustParse("0193f0a2-7c1e-7b55-9d2a-00000000bbbb")
	badAction.Action = "ran"

	for _, tt := range []struct {
		name string
		r    row
		want error
	}{
		{"duplicate id", base, contracts.ErrConflict},
		{"check violation", badAction, contracts.ErrInvalidInput},
	} {
		err := s.insert(t.Context(), tt.r)
		var pgErr *pgconn.PgError
		if !errors.Is(err, tt.want) || errors.As(err, &pgErr) {
			t.Errorf("%s: err = %v (pgx type exposed: %v), want %v", tt.name, err, pgErr != nil, tt.want)
		}
	}
}
