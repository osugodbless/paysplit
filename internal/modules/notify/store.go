package notify

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

type store struct {
	db database.Querier
}

// insertNotification returns false if the event was already recorded.
func (s *store) insertNotification(ctx context.Context, r notificationRow) (bool, error) {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO notify.notifications (id, user_id, type, event_key, title, body, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT ON CONSTRAINT notifications_once_per_event DO NOTHING`,
		r.ID, r.UserID, r.Type, r.EventKey, r.Title, r.Body, r.CreatedAt)
	if err != nil {
		return false, fmt.Errorf("insert notification: %w", mapError(err))
	}
	return tag.RowsAffected() == 1, nil
}

func (s *store) insertOutbox(ctx context.Context, id, notificationID uuid.UUID, now time.Time) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO notify.email_outbox (id, notification_id, status, next_attempt_at, created_at)
		VALUES ($1, $2, 'pending', $3, $3)`,
		id, notificationID, now)
	if err != nil {
		return fmt.Errorf("insert email outbox: %w", mapError(err))
	}
	return nil
}

// emailEnabled is true when the user has not switched the type off.
func (s *store) emailEnabled(ctx context.Context, userID uuid.UUID, t contracts.NotificationType) (bool, error) {
	var enabled bool
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT email_enabled FROM notify.notification_preferences WHERE user_id = $1 AND type = $2`,
		userID, string(t)).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read preference: %w", mapError(err))
	}
	return enabled, nil
}

// emailOff returns the optional notices the user switched email off for.
func (s *store) emailOff(ctx context.Context, userID uuid.UUID) (map[contracts.NotificationType]bool, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT type FROM notify.notification_preferences WHERE user_id = $1 AND NOT email_enabled`, userID)
	if err != nil {
		return nil, fmt.Errorf("read preferences: %w", mapError(err))
	}
	types, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("read preferences: %w", mapError(err))
	}
	off := make(map[contracts.NotificationType]bool, len(types))
	for _, t := range types {
		off[contracts.NotificationType(t)] = true
	}
	return off, nil
}

func (s *store) upsertPreference(ctx context.Context, userID uuid.UUID, t contracts.NotificationType, enabled bool, now time.Time) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO notify.notification_preferences (user_id, type, email_enabled, updated_at)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id, type) DO UPDATE SET email_enabled = EXCLUDED.email_enabled, updated_at = EXCLUDED.updated_at`,
		userID, string(t), enabled, now)
	if err != nil {
		return fmt.Errorf("save preference: %w", mapError(err))
	}
	return nil
}

func (s *store) listNotifications(ctx context.Context, userID uuid.UUID, after *position, unreadOnly bool, limit int) ([]Entry, error) {
	var at *time.Time
	var id uuid.UUID
	if after != nil {
		at, id = &after.CreatedAt, after.ID
	}
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT id, type, title, body, created_at, read_at FROM notify.notifications
		WHERE user_id = $1 AND type <> ALL($2)
		  AND (NOT $3::bool OR read_at IS NULL)
		  AND ($4::timestamptz IS NULL OR (created_at, id) < ($4, $5::uuid))
		ORDER BY created_at DESC, id DESC
		LIMIT $6`, userID, notInInbox(), unreadOnly, at, id, limit)
	if err != nil {
		return nil, fmt.Errorf("list notifications: %w", err)
	}
	entries, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Entry])
	if err != nil {
		return nil, fmt.Errorf("list notifications: %w", err)
	}
	return entries, nil
}

func (s *store) unreadCount(ctx context.Context, userID uuid.UUID) (int, error) {
	var n int
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT count(*) FROM notify.notifications
		WHERE user_id = $1 AND read_at IS NULL AND type <> ALL($2)`, userID, notInInbox()).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count unread notifications: %w", err)
	}
	return n, nil
}

func (s *store) markRead(ctx context.Context, userID, id uuid.UUID, now time.Time) (bool, error) {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE notify.notifications SET read_at = coalesce(read_at, $3)
		WHERE id = $1 AND user_id = $2 AND type <> ALL($4)`, id, userID, now, notInInbox())
	if err != nil {
		return false, fmt.Errorf("mark notification read: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (s *store) markAllRead(ctx context.Context, userID uuid.UUID, now time.Time) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE notify.notifications SET read_at = $2
		WHERE user_id = $1 AND read_at IS NULL AND type <> ALL($3)`, userID, now, notInInbox())
	if err != nil {
		return fmt.Errorf("mark all notifications read: %w", err)
	}
	return nil
}

// claimDue takes up to limit due rows, counts the attempt and pushes them
// to leaseUntil. SKIP LOCKED lets several workers claim without overlap.
func (s *store) claimDue(ctx context.Context, now, leaseUntil time.Time, limit int) ([]claimed, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		UPDATE notify.email_outbox o
		SET attempts = o.attempts + 1, next_attempt_at = $2
		FROM notify.notifications n
		WHERE n.id = o.notification_id
		  AND o.id IN (
			SELECT id FROM notify.email_outbox
			WHERE status = 'pending' AND next_attempt_at <= $1
			ORDER BY next_attempt_at
			LIMIT $3
			FOR UPDATE SKIP LOCKED)
		RETURNING o.id, o.attempts, n.user_id, n.title, n.body`,
		now, leaseUntil, limit)
	if err != nil {
		return nil, fmt.Errorf("claim email outbox: %w", mapError(err))
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (claimed, error) {
		var c claimed
		err := r.Scan(&c.ID, &c.Attempts, &c.UserID, &c.Title, &c.Body)
		return c, err
	})
	if err != nil {
		return nil, fmt.Errorf("claim email outbox: %w", mapError(err))
	}
	return out, nil
}

func (s *store) markSent(ctx context.Context, id uuid.UUID, now time.Time) error {
	return s.finish(ctx, `UPDATE notify.email_outbox SET status = 'sent', sent_at = $2, last_error = NULL
		WHERE id = $1 AND status = 'pending'`, id, now)
}

func (s *store) markFailed(ctx context.Context, id uuid.UUID, reason string) error {
	return s.finish(ctx, `UPDATE notify.email_outbox SET status = 'failed', last_error = $2
		WHERE id = $1 AND status = 'pending'`, id, reason)
}

func (s *store) reschedule(ctx context.Context, id uuid.UUID, at time.Time, reason string) error {
	return s.finish(ctx, `UPDATE notify.email_outbox SET next_attempt_at = $2, last_error = $3
		WHERE id = $1 AND status = 'pending'`, id, at, reason)
}

func (s *store) finish(ctx context.Context, sql string, args ...any) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx, sql, args...); err != nil {
		return fmt.Errorf("update email outbox: %w", mapError(err))
	}
	return nil
}

// mapError hides pgx types from callers. Non-PostgreSQL errors pass through.
func mapError(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	kind := errors.New("database error")
	switch pgErr.Code {
	case pgerrcode.UniqueViolation, pgerrcode.ForeignKeyViolation:
		kind = contracts.ErrConflict
	case pgerrcode.CheckViolation, pgerrcode.NotNullViolation,
		pgerrcode.CharacterNotInRepertoire, pgerrcode.UntranslatableCharacter:
		kind = contracts.ErrInvalidInput
	}
	return fmt.Errorf("%w (SQLSTATE %s, constraint %q)", kind, pgErr.Code, pgErr.ConstraintName)
}
