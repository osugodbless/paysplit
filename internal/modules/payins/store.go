package payins

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

const (
	statusInitiating = "initiating"
	statusProcessing = "processing"
	statusFailed     = "failed"
)

type payin struct {
	ID             uuid.UUID
	UserID         uuid.UUID
	AdminID        uuid.UUID
	Amount         int64
	Reference      string
	Status         string
	ProviderStatus string
	Reason         string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type store struct {
	db database.Querier
}

const columns = `id, user_id, admin_id, amount, reference, status, provider_status, failure_reason, created_at, updated_at`

func scan(row pgx.Row) (payin, error) {
	var p payin
	err := row.Scan(&p.ID, &p.UserID, &p.AdminID, &p.Amount, &p.Reference, &p.Status, &p.ProviderStatus, &p.Reason,
		&p.CreatedAt, &p.UpdatedAt)
	return p, err
}

func (s *store) insert(ctx context.Context, p payin) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx, `INSERT INTO payins.payins (`+columns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		p.ID, p.UserID, p.AdminID, p.Amount, p.Reference, p.Status, p.ProviderStatus, p.Reason, p.CreatedAt, p.UpdatedAt); err != nil {
		return fmt.Errorf("insert pay-in: %w", err)
	}
	return nil
}

// settle records the provider's answer. A pay-in that already failed
// stays failed.
func (s *store) settle(ctx context.Context, id uuid.UUID, status, providerStatus, reason string, at time.Time) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE payins.payins SET status = $2, provider_status = $3, failure_reason = $4, updated_at = $5
		 WHERE id = $1 AND status <> 'failed'`, id, status, providerStatus, reason, at); err != nil {
		return fmt.Errorf("settle pay-in: %w", err)
	}
	return nil
}

func (s *store) get(ctx context.Context, id uuid.UUID) (payin, error) {
	p, err := scan(database.FromContext(ctx, s.db).QueryRow(ctx, `SELECT `+columns+` FROM payins.payins WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return payin{}, contracts.ErrPayinNotFound
	}
	if err != nil {
		return payin{}, fmt.Errorf("get pay-in: %w", err)
	}
	return p, nil
}

// list returns the newest pay-ins, for one user when userID is set.
func (s *store) list(ctx context.Context, userID *uuid.UUID, limit int) ([]payin, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `SELECT `+columns+` FROM payins.payins
		WHERE $1::uuid IS NULL OR user_id = $1 ORDER BY created_at DESC, id DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("list pay-ins: %w", err)
	}
	defer rows.Close()
	var out []payin
	for rows.Next() {
		p, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("list pay-ins: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list pay-ins: %w", err)
	}
	return out, nil
}
