package idempotency

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/osugodbless/paysplit/internal/platform/database"
)

type keyStore interface {
	claim(ctx context.Context, r record) (claimed bool, existing record, err error)
	complete(ctx context.Context, id uuid.UUID, res response) (bool, error)
	release(ctx context.Context, id uuid.UUID) error
	purge(ctx context.Context, now time.Time, limit int) (int, error)
}

type store struct {
	db database.Querier
}

// claim inserts r as in flight. It also takes over a row that expired, or an
// in-flight claim for the same request that was abandoned. Otherwise it
// returns the row that holds the key.
func (s *store) claim(ctx context.Context, r record) (bool, record, error) {
	q := database.FromContext(ctx, s.db)
	var id uuid.UUID
	err := q.QueryRow(ctx, `
		INSERT INTO idempotency.keys AS k
		       (id, user_id, key, request_hash, status, created_at, locked_until, expires_at)
		VALUES ($1, $2, $3, $4, 'in_flight', $5, $6, $7)
		ON CONFLICT (user_id, key) DO UPDATE
		   SET id = EXCLUDED.id, request_hash = EXCLUDED.request_hash, status = 'in_flight',
		       response_status = NULL, content_type = '', response_body = NULL,
		       created_at = EXCLUDED.created_at, locked_until = EXCLUDED.locked_until,
		       expires_at = EXCLUDED.expires_at
		 WHERE k.expires_at <= EXCLUDED.created_at
		    OR (k.status = 'in_flight' AND k.locked_until <= EXCLUDED.created_at
		        AND k.request_hash = EXCLUDED.request_hash)
		RETURNING id`,
		r.ID, r.UserID, r.Key, r.RequestHash, r.CreatedAt, r.LockedUntil, r.ExpiresAt).Scan(&id)
	if err == nil {
		return true, record{}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, record{}, fmt.Errorf("claim idempotency key: %w", err)
	}
	var (
		existing record
		code     *int32
		body     []byte
	)
	err = q.QueryRow(ctx, `
		SELECT id, user_id, key, request_hash, status, response_status, content_type,
		       response_body, created_at, locked_until, expires_at
		  FROM idempotency.keys WHERE user_id = $1 AND key = $2`, r.UserID, r.Key).Scan(
		&existing.ID, &existing.UserID, &existing.Key, &existing.RequestHash, &existing.Status,
		&code, &existing.ContentType, &body, &existing.CreatedAt, &existing.LockedUntil, &existing.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		// Purged between the two statements: the caller retries the claim.
		return false, record{}, errRaced
	}
	if err != nil {
		return false, record{}, fmt.Errorf("read idempotency key: %w", err)
	}
	if code != nil {
		existing.ResponseStatus = int(*code)
	}
	existing.ResponseBody = body
	return false, existing, nil
}

var errRaced = errors.New("idempotency key changed while claiming it")

// complete stores the response on the claim with this id. It returns false
// when the claim is no longer ours.
func (s *store) complete(ctx context.Context, id uuid.UUID, res response) (bool, error) {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE idempotency.keys
		   SET status = 'done', response_status = $2, content_type = $3, response_body = $4
		 WHERE id = $1 AND status = 'in_flight'`, id, res.Status, res.ContentType, res.Body)
	if err != nil {
		return false, fmt.Errorf("complete idempotency key: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// release deletes an unfinished claim so the key can be retried.
func (s *store) release(ctx context.Context, id uuid.UUID) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx,
		`DELETE FROM idempotency.keys WHERE id = $1 AND status = 'in_flight'`, id); err != nil {
		return fmt.Errorf("release idempotency key: %w", err)
	}
	return nil
}

// purge deletes up to limit expired keys.
func (s *store) purge(ctx context.Context, now time.Time, limit int) (int, error) {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		DELETE FROM idempotency.keys WHERE id IN (
		    SELECT id FROM idempotency.keys WHERE expires_at <= $1 LIMIT $2)`, now, limit)
	if err != nil {
		return 0, fmt.Errorf("purge idempotency keys: %w", err)
	}
	return int(tag.RowsAffected()), nil
}
