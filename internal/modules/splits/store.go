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
	q := database.FromContext(ctx, s.db)
	var r Run
	err := q.QueryRow(ctx, `SELECT `+runColumns+` FROM splits.runs WHERE income_id = $1`, incomeID).
		Scan(&r.ID, &r.UserID, &r.IncomeID, &r.Trigger, &r.Base, &r.Available, &r.ToWallets, &r.ToBeneficiaries,
			&r.Remainder, &r.JournalID, &r.Status, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("run by income: %w", err)
	}
	rows, err := q.Query(ctx, `
		SELECT id, run_id, position, rule_id, rule_name, destination_type, destination_id, destination_name, method,
		       amount, basis_points, priority, requested, available, actual, status, skip_reason, created_at, updated_at
		  FROM splits.run_items WHERE run_id = $1 ORDER BY position`, r.ID)
	if err != nil {
		return nil, fmt.Errorf("run items: %w", err)
	}
	r.Items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Item, error) {
		var it Item
		err := row.Scan(&it.ID, &it.RunID, &it.Position, &it.RuleID, &it.RuleName, &it.DestinationType, &it.DestinationID,
			&it.DestinationName, &it.Method, &it.Amount, &it.BasisPoints, &it.Priority, &it.Requested, &it.Available,
			&it.Actual, &it.Status, &it.SkipReason, &it.CreatedAt, &it.UpdatedAt)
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
