package reporting

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

type store struct {
	db database.Querier
}

const columns = `id, user_id, source, source_id, type, status, amount, reference, description, COALESCE(category, ''),
	source_name, destination_type, destination_id, destination_name, occurred_at, updated_at, split_run_id,
	COALESCE(rule_name, ''), COALESCE(provider_reference, ''), COALESCE(failure_reason, ''), journal_id, ledger_account_id`

// insert adds r unless its source already has a row.
func (s *store) insert(ctx context.Context, r row) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO reporting.transactions (id, user_id, source, source_id, type, status, amount, reference, description,
		       category, source_name, destination_type, destination_id, destination_name, occurred_at, updated_at,
		       split_run_id, rule_name, provider_reference, journal_id, ledger_account_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)
		ON CONFLICT (source, source_id) DO NOTHING`,
		r.ID, r.UserID, r.Source, r.SourceID, r.Type, r.Status, r.Amount, r.Reference, r.Description, nullable(r.Category),
		r.SourceName, r.DestinationType, r.DestinationID, r.DestinationName, r.OccurredAt, r.UpdatedAt,
		r.SplitRunID, nullable(r.RuleName), nullable(r.ProviderReference), r.JournalID, r.LedgerAccountID); err != nil {
		return fmt.Errorf("record transaction: %w", err)
	}
	return nil
}

// progress applies u when its status, if any, moves the row forward:
// from pending or retrying to anything, from successful only to reversed.
func (s *store) progress(ctx context.Context, u contracts.HistoryUpdate, now time.Time) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE reporting.transactions
		   SET status = COALESCE($3, status),
		       reference = COALESCE($4, reference),
		       provider_reference = COALESCE($5, provider_reference),
		       failure_reason = COALESCE($6, failure_reason),
		       journal_id = COALESCE($7, journal_id),
		       ledger_account_id = COALESCE($8, ledger_account_id),
		       updated_at = $9
		 WHERE source = $1 AND source_id = $2
		   AND ($3::text IS NULL OR status IN ('pending', 'retrying') OR (status = 'successful' AND $3 = 'reversed'))`,
		u.Source, u.SourceID, nullable(string(u.Status)), nullable(u.Reference), nullable(u.ProviderReference),
		nullable(u.FailureReason), u.JournalID, u.LedgerAccountID, now); err != nil {
		return fmt.Errorf("progress transaction: %w", err)
	}
	return nil
}

// snapshot makes the unit of work one read-only view of the database, so
// every read in it sees the same moment. It must be the first statement.
func (s *store) snapshot(ctx context.Context) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx,
		`SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY`); err != nil {
		return fmt.Errorf("snapshot: %w", err)
	}
	return nil
}

// totals sums the user's successful movements that happened in [from, to),
// and every beneficiary transfer still waiting, whenever it started.
func (s *store) totals(ctx context.Context, userID uuid.UUID, from, to time.Time) (totals, error) {
	var t totals
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT COALESCE(sum(amount) FILTER (WHERE type = 'salary_received' AND status = 'successful'
		                                      AND occurred_at >= $2 AND occurred_at < $3), 0)::bigint,
		       COALESCE(sum(amount) FILTER (WHERE type = 'wallet_allocation' AND status = 'successful'
		                                      AND occurred_at >= $2 AND occurred_at < $3), 0)::bigint,
		       COALESCE(sum(amount) FILTER (WHERE type = 'beneficiary_transfer' AND status = 'successful'
		                                      AND occurred_at >= $2 AND occurred_at < $3), 0)::bigint,
		       COALESCE(sum(amount) FILTER (WHERE type = 'beneficiary_transfer' AND status IN ('pending', 'retrying')), 0)::bigint,
		       count(*) FILTER (WHERE type = 'beneficiary_transfer' AND status IN ('pending', 'retrying'))
		  FROM reporting.transactions
		 WHERE user_id = $1`, userID, from, to).Scan(&t.received, &t.toWallets, &t.toBeneficiaries, &t.pending, &t.pendingCount)
	if err != nil {
		return totals{}, fmt.Errorf("transaction totals: %w", err)
	}
	return t, nil
}

// get returns the user's row, or ErrTransactionNotFound.
func (s *store) get(ctx context.Context, userID, id uuid.UUID) (row, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx,
		`SELECT `+columns+` FROM reporting.transactions WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return row{}, fmt.Errorf("transaction: %w", err)
	}
	r, err := pgx.CollectExactlyOneRow(rows, scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return row{}, contracts.ErrTransactionNotFound
	}
	if err != nil {
		return row{}, fmt.Errorf("transaction: %w", err)
	}
	return r, nil
}

// list returns up to f.Limit of the user's rows matching f, newest first.
func (s *store) list(ctx context.Context, userID uuid.UUID, f contracts.TransactionFilter) ([]row, error) {
	var search *string
	if f.Search != "" {
		p := "%" + likeEscaper.Replace(f.Search) + "%"
		search = &p
	}
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT `+columns+`
		  FROM reporting.transactions t
		 WHERE user_id = $1
		   AND ($2::text IS NULL OR type = $2)
		   AND ($3::text IS NULL OR status = $3)
		   AND ($4::uuid IS NULL OR destination_id = $4)
		   AND ($5::timestamptz IS NULL OR occurred_at >= $5)
		   AND ($6::timestamptz IS NULL OR occurred_at < $6)
		   AND ($7::text IS NULL OR reference ILIKE $7 ESCAPE '\' OR description ILIKE $7 ESCAPE '\')
		   AND ($8::uuid IS NULL OR (occurred_at, id) <
		        (SELECT b.occurred_at, b.id FROM reporting.transactions b WHERE b.id = $8 AND b.user_id = $1))
		 ORDER BY occurred_at DESC, id DESC
		 LIMIT $9`,
		userID, nullable(string(f.Type)), nullable(string(f.Status)), f.DestinationID, f.From, f.To, search, f.Before, f.Limit)
	if err != nil {
		return nil, fmt.Errorf("transactions: %w", err)
	}
	out, err := pgx.CollectRows(rows, scan)
	if err != nil {
		return nil, fmt.Errorf("transactions: %w", err)
	}
	return out, nil
}

// statement returns up to limit of the user's rows in [from, to), oldest
// first.
func (s *store) statement(ctx context.Context, userID uuid.UUID, from, to time.Time, limit int) ([]row, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT `+columns+`
		  FROM reporting.transactions
		 WHERE user_id = $1 AND occurred_at >= $2 AND occurred_at < $3
		 ORDER BY occurred_at, id
		 LIMIT $4`, userID, from, to, limit)
	if err != nil {
		return nil, fmt.Errorf("statement: %w", err)
	}
	out, err := pgx.CollectRows(rows, scan)
	if err != nil {
		return nil, fmt.Errorf("statement: %w", err)
	}
	return out, nil
}

func scan(rw pgx.CollectableRow) (row, error) {
	var r row
	err := rw.Scan(&r.ID, &r.UserID, &r.Source, &r.SourceID, &r.Type, &r.Status, &r.Amount, &r.Reference, &r.Description,
		&r.Category, &r.SourceName, &r.DestinationType, &r.DestinationID, &r.DestinationName, &r.OccurredAt, &r.UpdatedAt,
		&r.SplitRunID, &r.RuleName, &r.ProviderReference, &r.FailureReason, &r.JournalID, &r.LedgerAccountID)
	return r, err
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

type scheduledRun struct {
	cursor uuid.UUID
	done   bool
}

// lockRun returns the job's run for period, created if new, locked until
// the unit of work ends.
func (s *store) lockRun(ctx context.Context, job, period string, now time.Time) (scheduledRun, error) {
	q := database.FromContext(ctx, s.db)
	if _, err := q.Exec(ctx, `
		INSERT INTO reporting.scheduled_runs (job, period, updated_at) VALUES ($1, $2, $3)
		ON CONFLICT (job, period) DO NOTHING`, job, period, now); err != nil {
		return scheduledRun{}, fmt.Errorf("start scheduled run: %w", err)
	}
	var r scheduledRun
	var cursor *uuid.UUID
	err := q.QueryRow(ctx, `
		SELECT cursor, completed_at IS NOT NULL FROM reporting.scheduled_runs
		 WHERE job = $1 AND period = $2 FOR UPDATE`, job, period).Scan(&cursor, &r.done)
	if err != nil {
		return scheduledRun{}, fmt.Errorf("lock scheduled run: %w", err)
	}
	if cursor != nil {
		r.cursor = *cursor
	}
	return r, nil
}

func (s *store) advanceRun(ctx context.Context, job, period string, cursor uuid.UUID, sent int, done bool, now time.Time) error {
	var c *uuid.UUID
	if cursor != uuid.Nil {
		c = &cursor
	}
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE reporting.scheduled_runs
		   SET cursor = $3, sent = sent + $4, completed_at = CASE WHEN $5 THEN $6::timestamptz END, updated_at = $6
		 WHERE job = $1 AND period = $2`, job, period, c, sent, done, now)
	if err != nil {
		return fmt.Errorf("advance scheduled run: %w", err)
	}
	return nil
}

// activeUsers returns users with a successful movement in [from, to), in id
// order after `after`.
func (s *store) activeUsers(ctx context.Context, from, to time.Time, after uuid.UUID, limit int) ([]uuid.UUID, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT DISTINCT user_id FROM reporting.transactions
		 WHERE status = 'successful' AND occurred_at >= $1 AND occurred_at < $2 AND user_id > $3
		 ORDER BY user_id LIMIT $4`, from, to, after, limit)
	if err != nil {
		return nil, fmt.Errorf("active users: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("active users: %w", err)
	}
	return ids, nil
}
