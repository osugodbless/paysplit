package splits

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

// lockUser serializes one user's split runs until the transaction ends.
func (s *store) lockUser(ctx context.Context, userID uuid.UUID) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('splits:' || $1::text, 0))`, userID); err != nil {
		return fmt.Errorf("lock user splits: %w", err)
	}
	return nil
}

const runColumns = `id, user_id, income_id, trigger, base, available, to_wallets, to_beneficiaries, remainder, journal_id,
	status, created_at, updated_at`

// runByIncome returns the income's run with its items, or nil.
func (s *store) runByIncome(ctx context.Context, incomeID uuid.UUID) (*Run, error) {
	r, err := s.run(ctx, `SELECT `+runColumns+` FROM splits.runs WHERE income_id = $1`, incomeID)
	if err != nil || r == nil {
		return nil, err
	}
	return r, nil
}

// userRun returns the user's run with its items, or nil.
func (s *store) userRun(ctx context.Context, userID, id uuid.UUID) (*Run, error) {
	return s.run(ctx, `SELECT `+runColumns+` FROM splits.runs WHERE id = $1 AND user_id = $2`, id, userID)
}

// runSummary is a run in the history, with its items counted by status.
type runSummary struct {
	Run
	successful, pending, failed, skipped int
}

// userRuns returns up to limit of the user's runs, newest first, after the
// run before when it is set.
func (s *store) userRuns(ctx context.Context, userID uuid.UUID, before *uuid.UUID, limit int) ([]runSummary, error) {
	return s.summaries(ctx, `
		 WHERE r.user_id = $1
		   AND ($2::uuid IS NULL OR (r.created_at, r.id) <
		        (SELECT b.created_at, b.id FROM splits.runs b WHERE b.id = $2 AND b.user_id = $1))
		 ORDER BY r.created_at DESC, r.id DESC
		 LIMIT $3`, userID, before, limit)
}

// incomeRuns returns the runs of the incomes, in no order.
func (s *store) incomeRuns(ctx context.Context, incomeIDs []uuid.UUID) ([]runSummary, error) {
	return s.summaries(ctx, ` WHERE r.income_id = ANY($1)`, incomeIDs)
}

// summaries reads runs with their items counted, narrowed by where, which
// is always a constant from this file.
func (s *store) summaries(ctx context.Context, where string, args ...any) ([]runSummary, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT r.id, r.user_id, r.income_id, r.trigger, r.base, r.available, r.to_wallets, r.to_beneficiaries, r.remainder,
		       r.journal_id, r.status, r.created_at, r.updated_at, c.successful, c.pending, c.failed, c.skipped
		  FROM splits.runs r
		 CROSS JOIN LATERAL (
		       SELECT count(*) FILTER (WHERE i.status = 'successful') AS successful,
		              count(*) FILTER (WHERE i.status = 'pending') AS pending,
		              count(*) FILTER (WHERE i.status = 'failed') AS failed,
		              count(*) FILTER (WHERE i.status = 'skipped') AS skipped
		         FROM splits.run_items i WHERE i.run_id = r.id) c`+where, args...)
	if err != nil {
		return nil, fmt.Errorf("split runs: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (runSummary, error) {
		var r runSummary
		err := row.Scan(&r.ID, &r.UserID, &r.IncomeID, &r.Trigger, &r.Base, &r.Available, &r.ToWallets, &r.ToBeneficiaries,
			&r.Remainder, &r.JournalID, &r.Status, &r.CreatedAt, &r.UpdatedAt, &r.successful, &r.pending, &r.failed, &r.skipped)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("split runs: %w", err)
	}
	return out, nil
}

// lockRunOfItem locks the run holding the item until the transaction ends
// and returns it with its items, or nil.
func (s *store) lockRunOfItem(ctx context.Context, itemID uuid.UUID) (*Run, error) {
	return s.run(ctx, `SELECT `+runColumns+` FROM splits.runs
		WHERE id = (SELECT run_id FROM splits.run_items WHERE id = $1) FOR UPDATE`, itemID)
}

func (s *store) run(ctx context.Context, query string, args ...any) (*Run, error) {
	q := database.FromContext(ctx, s.db)
	var r Run
	err := q.QueryRow(ctx, query, args...).
		Scan(&r.ID, &r.UserID, &r.IncomeID, &r.Trigger, &r.Base, &r.Available, &r.ToWallets, &r.ToBeneficiaries,
			&r.Remainder, &r.JournalID, &r.Status, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("split run: %w", err)
	}
	rows, err := q.Query(ctx, `
		SELECT id, run_id, position, rule_id, rule_name, destination_type, destination_id, destination_name, method,
		       amount, basis_points, priority, requested, available, actual, status, skip_reason, failure_reason,
		       created_at, updated_at
		  FROM splits.run_items WHERE run_id = $1 ORDER BY position`, r.ID)
	if err != nil {
		return nil, fmt.Errorf("run items: %w", err)
	}
	r.Items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Item, error) {
		var it Item
		err := row.Scan(&it.ID, &it.RunID, &it.Position, &it.RuleID, &it.RuleName, &it.DestinationType, &it.DestinationID,
			&it.DestinationName, &it.Method, &it.Amount, &it.BasisPoints, &it.Priority, &it.Requested, &it.Available,
			&it.Actual, &it.Status, &it.SkipReason, &it.FailureReason, &it.CreatedAt, &it.UpdatedAt)
		return it, err
	})
	if err != nil {
		return nil, fmt.Errorf("run items: %w", err)
	}
	return &r, nil
}

func (s *store) insertRun(ctx context.Context, r Run) error {
	q := database.FromContext(ctx, s.db)
	if _, err := q.Exec(ctx, `INSERT INTO splits.runs (`+runColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		r.ID, r.UserID, r.IncomeID, r.Trigger, r.Base, r.Available, r.ToWallets, r.ToBeneficiaries, r.Remainder,
		r.JournalID, r.Status, r.CreatedAt, r.UpdatedAt); err != nil {
		return fmt.Errorf("insert split run: %w", err)
	}
	for _, it := range r.Items {
		if _, err := q.Exec(ctx, `
			INSERT INTO splits.run_items (id, run_id, position, rule_id, rule_name, destination_type, destination_id,
			                              destination_name, method, amount, basis_points, priority, requested, available,
			                              actual, status, skip_reason, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)`,
			it.ID, it.RunID, it.Position, it.RuleID, it.RuleName, it.DestinationType, it.DestinationID, it.DestinationName,
			it.Method, it.Amount, it.BasisPoints, it.Priority, it.Requested, it.Available, it.Actual, it.Status,
			it.SkipReason, it.CreatedAt, it.UpdatedAt); err != nil {
			return fmt.Errorf("insert split run item: %w", err)
		}
	}
	return nil
}

// holdAccount returns the user's payout hold ledger account, or uuid.Nil.
func (s *store) holdAccount(ctx context.Context, userID uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := database.FromContext(ctx, s.db).QueryRow(ctx,
		`SELECT ledger_account_id FROM splits.payout_holds WHERE user_id = $1`, userID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("payout hold account: %w", err)
	}
	return id, nil
}

func (s *store) insertHold(ctx context.Context, userID, ledgerID uuid.UUID, at time.Time) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx,
		`INSERT INTO splits.payout_holds (user_id, ledger_account_id, created_at) VALUES ($1, $2, $3)`,
		userID, ledgerID, at); err != nil {
		return fmt.Errorf("insert payout hold account: %w", err)
	}
	return nil
}

// updateItem saves an item's outcome, if it is still in status from.
func (s *store) updateItem(ctx context.Context, it Item, from ItemStatus) error {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE splits.run_items SET status = $3, actual = $4, failure_reason = $5, updated_at = $6
		 WHERE id = $1 AND status = $2`, it.ID, from, it.Status, it.Actual, it.FailureReason, it.UpdatedAt)
	if err != nil {
		return fmt.Errorf("update split item: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("update split item %s: it is no longer %s", it.ID, from)
	}
	return nil
}

// updateRun saves a run's totals and status.
func (s *store) updateRun(ctx context.Context, r Run) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE splits.runs SET to_beneficiaries = $2, remainder = $3, status = $4, updated_at = $5 WHERE id = $1`,
		r.ID, r.ToBeneficiaries, r.Remainder, r.Status, r.UpdatedAt); err != nil {
		return fmt.Errorf("update split run: %w", err)
	}
	return nil
}
