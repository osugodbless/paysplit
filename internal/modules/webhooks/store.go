package webhooks

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

type store struct {
	db database.Querier
}

type newEvent struct {
	ID         uuid.UUID
	Provider   string
	Key        string
	Type       string
	Payload    []byte
	ReceivedAt time.Time
}

// insert stores an event once per (provider, key) and reports whether this
// call stored it.
func (s *store) insert(ctx context.Context, e newEvent) (bool, error) {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO webhooks.events (id, provider, event_key, event_type, payload, status, next_attempt_at, received_at)
		VALUES ($1, $2, $3, $4, $5, 'pending', $6, $6)
		ON CONFLICT (provider, event_key) DO NOTHING`,
		e.ID, e.Provider, e.Key, e.Type, e.Payload, e.ReceivedAt)
	if err != nil {
		return false, fmt.Errorf("store webhook event: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// claimDue takes up to limit due events, oldest first, counts the attempt
// and pushes them to leaseUntil. SKIP LOCKED lets several workers claim
// without overlap.
func (s *store) claimDue(ctx context.Context, now, leaseUntil time.Time, limit int) ([]contracts.WebhookEvent, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		UPDATE webhooks.events SET attempts = attempts + 1, next_attempt_at = $2
		WHERE id IN (
			SELECT id FROM webhooks.events
			WHERE status = 'pending' AND next_attempt_at <= $1
			ORDER BY received_at, id
			LIMIT $3
			FOR UPDATE SKIP LOCKED)
		RETURNING id, provider, event_type, payload, received_at, attempts`, now, leaseUntil, limit)
	if err != nil {
		return nil, fmt.Errorf("claim webhook events: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (contracts.WebhookEvent, error) {
		var e contracts.WebhookEvent
		var payload []byte
		err := r.Scan(&e.ID, &e.Provider, &e.Type, &payload, &e.ReceivedAt, &e.Attempt)
		e.Payload = json.RawMessage(payload)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("claim webhook events: %w", err)
	}
	// RETURNING order is not guaranteed; hand them out oldest first.
	sortByReceived(out)
	return out, nil
}

func (s *store) finish(ctx context.Context, id uuid.UUID, status string, now time.Time, reason *string) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE webhooks.events SET status = $2, processed_at = $3, last_error = $4
		WHERE id = $1 AND status = 'pending'`, id, status, now, reason)
	if err != nil {
		return fmt.Errorf("finish webhook event: %w", err)
	}
	return nil
}

func (s *store) reschedule(ctx context.Context, id uuid.UUID, at time.Time, reason string) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE webhooks.events SET next_attempt_at = $2, last_error = $3
		WHERE id = $1 AND status = 'pending'`, id, at, reason)
	if err != nil {
		return fmt.Errorf("reschedule webhook event: %w", err)
	}
	return nil
}

// replay puts a failed event back in the queue with a fresh attempt count.
func (s *store) replay(ctx context.Context, id uuid.UUID, now time.Time) (bool, error) {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE webhooks.events SET status = 'pending', attempts = 0, next_attempt_at = $2, last_error = NULL,
		       processed_at = NULL
		WHERE id = $1 AND status = 'failed'`, id, now)
	if err != nil {
		return false, fmt.Errorf("replay webhook event: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
