package auth

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

var _ contracts.AuthStore = (*store)(nil)

type store struct {
	db database.Querier
}

const userColumns = `id, first_name, last_name, email, password_hash, email_verified_at, created_at, updated_at`

// CreateUser uses ON CONFLICT so a taken email doesn't abort the
// surrounding transaction.
func (s *store) CreateUser(ctx context.Context, u *contracts.User) error {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO auth.users (`+userColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (email) DO NOTHING`,
		u.ID, u.FirstName, u.LastName, u.Email, u.PasswordHash, u.EmailVerifiedAt, u.CreatedAt, u.UpdatedAt)
	if err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrUserAlreadyExists
	}
	return nil
}

func (s *store) GetUserByEmail(ctx context.Context, email string) (*contracts.User, error) {
	return s.getUser(ctx, "email", email)
}

func (s *store) GetUserByID(ctx context.Context, id uuid.UUID) (*contracts.User, error) {
	return s.getUser(ctx, "id", id)
}

// getUser looks up by column, which is always a constant from this file.
func (s *store) getUser(ctx context.Context, column string, value any) (*contracts.User, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx,
		`SELECT `+userColumns+` FROM auth.users WHERE `+column+` = $1`, value)
	if err != nil {
		return nil, fmt.Errorf("get user by %s: %w", column, err)
	}
	u, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[contracts.User])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, contracts.ErrUserNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get user by %s: %w", column, err)
	}
	return &u, nil
}
