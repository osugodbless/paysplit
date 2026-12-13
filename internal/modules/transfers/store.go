package transfers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/osugodbless/paysplit/internal/platform/database"
)

type store struct {
	db database.Querier
}

const columns = `id, user_id, run_id, item_id, beneficiary_id, recipient_code, amount, reason, attempt, reference, status,
	transfer_code, failure_reason, last_error, sent_at, created_at, updated_at`

func scan(row pgx.Row) (Transfer, error) {
	var t Transfer
	err := row.Scan(&t.ID, &t.UserID, &t.RunID, &t.ItemID, &t.BeneficiaryID, &t.RecipientCode, &t.Amount, &t.Reason,
		&t.Attempt, &t.Reference, &t.Status, &t.TransferCode, &t.FailureReason, &t.LastError, &t.SentAt, &t.CreatedAt,
		&t.UpdatedAt)
	return t, err
}

// insertQueued adds the item's next attempt, unless the item already has a
// live transfer. It reports whether it added one.
func (s *store) insertQueued(ctx context.Context, t Transfer) (bool, error) {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO transfers.transfers (id, user_id, run_id, item_id, beneficiary_id, recipient_code, amount, reason,
		                                 attempt, reference, status, next_attempt_at, created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, COALESCE(MAX(attempt), 0) + 1, $9, 'queued', $10, $10, $10
		  FROM transfers.transfers WHERE item_id = $4
		ON CONFLICT DO NOTHING`,
		t.ID, t.UserID, t.RunID, t.ItemID, t.BeneficiaryID, t.RecipientCode, t.Amount, t.Reason, t.Reference, t.CreatedAt)
	if err != nil {
		return false, fmt.Errorf("queue transfer: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// claimQueued locks the oldest queued transfer that is due and no other
// worker holds, or returns nil.
func (s *store) claimQueued(ctx context.Context, now time.Time) (*Transfer, error) {
	t, err := scan(database.FromContext(ctx, s.db).QueryRow(ctx, `SELECT `+columns+` FROM transfers.transfers
		WHERE status = 'queued' AND next_attempt_at <= $1 ORDER BY next_attempt_at, id LIMIT 1 FOR UPDATE SKIP LOCKED`, now))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim queued transfer: %w", err)
	}
	return &t, nil
}

// lockUser serializes one user's limit checks until the transaction ends.
func (s *store) lockUser(ctx context.Context, userID uuid.UUID) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('transfers:' || $1::text, 0))`, userID); err != nil {
		return fmt.Errorf("lock user transfers: %w", err)
	}
	return nil
}

// sentSince is the kobo the user has handed to the provider since since,
// counting every transfer that may still pay out.
func (s *store) sentSince(ctx context.Context, userID uuid.UUID, since time.Time) (int64, error) {
	var sum int64
	if err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT COALESCE(SUM(amount), 0)::bigint FROM transfers.transfers
		 WHERE user_id = $1 AND sent_at >= $2 AND status IN ('sending', 'submitted', 'unknown', 'successful')`,
		userID, since).Scan(&sum); err != nil {
		return 0, fmt.Errorf("transfers sent today: %w", err)
	}
	return sum, nil
}

// move changes a transfer's status from one it is known to be in, so a
// state is never left twice.
func (s *store) move(ctx context.Context, t Transfer, from Status) error {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE transfers.transfers
		   SET status = $3, transfer_code = $4, failure_reason = $5, last_error = $6, sent_at = $7, updated_at = $8
		 WHERE id = $1 AND status = $2`,
		t.ID, from, t.Status, t.TransferCode, t.FailureReason, t.LastError, t.SentAt, t.UpdatedAt)
	if err != nil {
		return fmt.Errorf("transfer %s to %s: %w", from, t.Status, err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("transfer %s is no longer %s", t.ID, from)
	}
	return nil
}

// postpone puts a queued transfer back until at, with the error that
// stopped it.
func (s *store) postpone(ctx context.Context, id uuid.UUID, now, at time.Time, lastErr *string) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE transfers.transfers SET next_attempt_at = $3, last_error = $4, updated_at = $2
		 WHERE id = $1 AND status = 'queued'`, id, now, at, lastErr); err != nil {
		return fmt.Errorf("postpone transfer: %w", err)
	}
	return nil
}

// byReference returns the transfer with this reference, or nil; lock
// holds its row until the transaction ends.
func (s *store) byReference(ctx context.Context, ref string, lock bool) (*Transfer, error) {
	q := `SELECT ` + columns + ` FROM transfers.transfers WHERE reference = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	t, err := scan(database.FromContext(ctx, s.db).QueryRow(ctx, q, ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("transfer by reference: %w", err)
	}
	return &t, nil
}

// itemTransfers lists the item's attempts, oldest first.
func (s *store) itemTransfers(ctx context.Context, itemID uuid.UUID) ([]Transfer, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx,
		`SELECT `+columns+` FROM transfers.transfers WHERE item_id = $1 ORDER BY attempt`, itemID)
	if err != nil {
		return nil, fmt.Errorf("item transfers: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Transfer, error) { return scan(r) })
	if err != nil {
		return nil, fmt.Errorf("item transfers: %w", err)
	}
	return out, nil
}
