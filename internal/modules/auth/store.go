package auth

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

var _ contracts.AuthStore = (*store)(nil)

type store struct {
	db database.Querier
}

const userColumns = `id, first_name, last_name, email, password_hash, email_verified_at, created_at, updated_at, role`

// userSelect reads userColumns plus the profile, in contracts.User order.
const userSelect = userColumns + `, COALESCE(country, ''), COALESCE(phone, ''), COALESCE(salary_day, 0), closed_at`

// CreateUser uses ON CONFLICT so a taken email doesn't abort the
// surrounding transaction.
func (s *store) CreateUser(ctx context.Context, u *contracts.User) error {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO auth.users (`+userColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (email) DO NOTHING`,
		u.ID, u.FirstName, u.LastName, u.Email, u.PasswordHash, u.EmailVerifiedAt, u.CreatedAt, u.UpdatedAt, u.Role)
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
		`SELECT `+userSelect+` FROM auth.users WHERE `+column+` = $1`, value)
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

func (s *store) MarkEmailVerified(ctx context.Context, userID uuid.UUID, at time.Time) error {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE auth.users
		SET email_verified_at = COALESCE(email_verified_at, $2), updated_at = $2
		WHERE id = $1`, userID, at)
	if err != nil {
		return fmt.Errorf("mark email verified: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrUserNotFound
	}
	return nil
}

const tokenColumns = `id, user_id, purpose, code_hash, attempts, expires_at, created_at, consumed_at` //nolint:gosec // column names

// InsertToken uses ON CONFLICT so a concurrent issue doesn't abort the
// surrounding transaction.
func (s *store) InsertToken(ctx context.Context, t *contracts.Token) error {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO auth.tokens (`+tokenColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (user_id, purpose) WHERE consumed_at IS NULL DO NOTHING`,
		t.ID, t.UserID, t.Purpose, t.CodeHash, t.Attempts, t.ExpiresAt, t.CreatedAt, t.ConsumedAt)
	if err != nil {
		return fmt.Errorf("insert token: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrLiveTokenExists
	}
	return nil
}

func (s *store) ConsumeLiveTokens(ctx context.Context, userID uuid.UUID, purpose contracts.TokenPurpose, at time.Time) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE auth.tokens SET consumed_at = $3
		WHERE user_id = $1 AND purpose = $2 AND consumed_at IS NULL`, userID, purpose, at)
	if err != nil {
		return fmt.Errorf("consume live tokens: %w", err)
	}
	return nil
}

func (s *store) LockLiveToken(ctx context.Context, userID uuid.UUID, purpose contracts.TokenPurpose) (*contracts.Token, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT `+tokenColumns+` FROM auth.tokens
		WHERE user_id = $1 AND purpose = $2 AND consumed_at IS NULL
		FOR UPDATE`, userID, purpose)
	if err != nil {
		return nil, fmt.Errorf("lock live token: %w", err)
	}
	t, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[contracts.Token])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, contracts.ErrTokenNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock live token: %w", err)
	}
	return &t, nil
}

func (s *store) UpdateToken(ctx context.Context, t *contracts.Token) error {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE auth.tokens SET attempts = $2, consumed_at = $3 WHERE id = $1`,
		t.ID, t.Attempts, t.ConsumedAt)
	if err != nil {
		return fmt.Errorf("update token: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrTokenNotFound
	}
	return nil
}

func (s *store) RecentTokens(ctx context.Context, userID uuid.UUID, purpose contracts.TokenPurpose, since time.Time) (int, time.Time, error) {
	var (
		n      int
		latest *time.Time
	)
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT count(*), max(created_at) FROM auth.tokens
		WHERE user_id = $1 AND purpose = $2 AND created_at >= $3`, userID, purpose, since).Scan(&n, &latest)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("recent tokens: %w", err)
	}
	if latest == nil {
		return 0, time.Time{}, nil
	}
	return n, *latest, nil
}

func (s *store) LockUser(ctx context.Context, id uuid.UUID) error {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `SELECT 1 FROM auth.users WHERE id = $1 FOR UPDATE`, id)
	if err != nil {
		return fmt.Errorf("lock user: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrUserNotFound
	}
	return nil
}

const sessionColumns = `id, family_id, user_id, access_hash, refresh_hash, access_expires_at,
	refresh_expires_at, created_at, rotated_at, revoked_at, parent_id, user_agent`

func (s *store) CreateSession(ctx context.Context, ss *contracts.Session) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO auth.sessions (`+sessionColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		ss.ID, ss.FamilyID, ss.UserID, ss.AccessHash, ss.RefreshHash, ss.AccessExpiresAt,
		ss.RefreshExpiresAt, ss.CreatedAt, ss.RotatedAt, ss.RevokedAt, ss.ParentID, ss.UserAgent)
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

func (s *store) SessionOwner(ctx context.Context, refreshHash []byte) (uuid.UUID, error) {
	var id uuid.UUID
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT user_id FROM auth.sessions WHERE refresh_hash = $1`, refreshHash).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, contracts.ErrSessionNotFound
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("find session owner: %w", err)
	}
	return id, nil
}

func (s *store) LockSessionByRefresh(ctx context.Context, refreshHash []byte) (*contracts.Session, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT `+sessionColumns+` FROM auth.sessions WHERE refresh_hash = $1 FOR UPDATE`, refreshHash)
	if err != nil {
		return nil, fmt.Errorf("lock session: %w", err)
	}
	ss, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[contracts.Session])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, contracts.ErrSessionNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock session: %w", err)
	}
	return &ss, nil
}

func (s *store) MarkSessionRotated(ctx context.Context, id uuid.UUID, at time.Time) error {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE auth.sessions SET rotated_at = $2 WHERE id = $1 AND rotated_at IS NULL`, id, at)
	if err != nil {
		return fmt.Errorf("rotate session: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrSessionNotFound
	}
	return nil
}

func (s *store) ReplacementRotated(ctx context.Context, id uuid.UUID) (bool, error) {
	var rotated bool
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM auth.sessions WHERE parent_id = $1 AND rotated_at IS NOT NULL)`, id).Scan(&rotated)
	if err != nil {
		return false, fmt.Errorf("check replacement: %w", err)
	}
	return rotated, nil
}

func (s *store) RevokeFamily(ctx context.Context, familyID uuid.UUID, at time.Time) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE auth.sessions SET revoked_at = $2 WHERE family_id = $1 AND revoked_at IS NULL`, familyID, at)
	if err != nil {
		return fmt.Errorf("revoke session family: %w", err)
	}
	return nil
}

func (s *store) RevokeUserSessions(ctx context.Context, userID uuid.UUID, at time.Time) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE auth.sessions SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`, userID, at)
	if err != nil {
		return fmt.Errorf("revoke user sessions: %w", err)
	}
	return nil
}

func (s *store) PrincipalByAccess(ctx context.Context, accessHash []byte, now time.Time) (contracts.Principal, error) {
	var p contracts.Principal
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT s.user_id, s.id, s.family_id, u.role
		FROM auth.sessions s JOIN auth.users u ON u.id = s.user_id
		WHERE s.access_hash = $1 AND s.rotated_at IS NULL AND s.revoked_at IS NULL
		  AND s.access_expires_at > $2`, accessHash, now).Scan(&p.UserID, &p.SessionID, &p.FamilyID, &p.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return contracts.Principal{}, contracts.ErrSessionNotFound
	}
	if err != nil {
		return contracts.Principal{}, fmt.Errorf("find session: %w", err)
	}
	return p, nil
}

func (s *store) CloseUser(ctx context.Context, userID uuid.UUID, at time.Time) error {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx,
		`UPDATE auth.users SET closed_at = $2, updated_at = $2 WHERE id = $1 AND closed_at IS NULL`, userID, at)
	if err != nil {
		return fmt.Errorf("close user: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrUserNotFound
	}
	return nil
}

func (s *store) ReopenUser(ctx context.Context, userID uuid.UUID, at time.Time) error {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx,
		`UPDATE auth.users SET closed_at = NULL, updated_at = $2 WHERE id = $1 AND closed_at IS NOT NULL`, userID, at)
	if err != nil {
		return fmt.Errorf("reopen user: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrUserNotFound
	}
	return nil
}

func (s *store) SetPassword(ctx context.Context, userID uuid.UUID, hash string, at time.Time) error {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE auth.users
		SET password_hash = $2, failed_logins = 0, locked_until = NULL, updated_at = $3
		WHERE id = $1`, userID, hash, at)
	if err != nil {
		return fmt.Errorf("set password: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrUserNotFound
	}
	return nil
}

func (s *store) LoginFailures(ctx context.Context, userID uuid.UUID) (int, *time.Time, error) {
	var (
		n     int
		until *time.Time
	)
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT failed_logins, locked_until FROM auth.users WHERE id = $1`, userID).Scan(&n, &until)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, contracts.ErrUserNotFound
	}
	if err != nil {
		return 0, nil, fmt.Errorf("read login failures: %w", err)
	}
	return n, until, nil
}

func (s *store) SetLoginFailures(ctx context.Context, userID uuid.UUID, failures int, lockedUntil *time.Time) error {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE auth.users SET failed_logins = $2, locked_until = $3 WHERE id = $1`, userID, failures, lockedUntil)
	if err != nil {
		return fmt.Errorf("set login failures: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrUserNotFound
	}
	return nil
}

func (s *store) RevokeOtherSessions(ctx context.Context, userID, keepFamily uuid.UUID, at time.Time) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE auth.sessions SET revoked_at = $3
		WHERE user_id = $1 AND family_id <> $2 AND revoked_at IS NULL`, userID, keepFamily, at)
	if err != nil {
		return fmt.Errorf("revoke other sessions: %w", err)
	}
	return nil
}

func (s *store) SessionHistory(ctx context.Context, userID uuid.UUID, userAgent string, since time.Time) (bool, bool, error) {
	var anySession, known bool
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT count(*) > 0, coalesce(bool_or(user_agent = $2), false)
		FROM auth.sessions WHERE user_id = $1 AND created_at >= $3`, userID, userAgent, since).Scan(&anySession, &known)
	if err != nil {
		return false, false, fmt.Errorf("read session history: %w", err)
	}
	return anySession, known, nil
}

func (s *store) UpdateProfile(ctx context.Context, userID uuid.UUID, u contracts.ProfileUpdate) error {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE auth.users
		SET first_name = $2, last_name = $3, country = NULLIF($4, ''), phone = NULLIF($5, ''),
		    salary_day = NULLIF($6, 0), updated_at = $7
		WHERE id = $1`, userID, u.FirstName, u.LastName, u.Country, u.Phone, u.SalaryDay, u.At)
	if err != nil {
		return fmt.Errorf("update profile: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrUserNotFound
	}
	return nil
}
