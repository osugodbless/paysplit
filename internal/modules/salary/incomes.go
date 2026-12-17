package salary

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

var _ contracts.SalaryIncomeDirectory = directory{}

const incomeRecordColumns = `id, user_id, amount, provider_reference, provider_transaction_id, channel, paid_at, created_at, split_status`

func scanIncomeRecord(row pgx.Row) (contracts.IncomeRecord, error) {
	var r contracts.IncomeRecord
	if err := row.Scan(&r.ID, &r.UserID, &r.Amount, &r.Reference, &r.ProviderTransactionID, &r.Channel, &r.PaidAt, &r.RecordedAt,
		&r.SplitStatus); err != nil {
		return contracts.IncomeRecord{}, err
	}
	r.PaidAt, r.RecordedAt = r.PaidAt.UTC(), r.RecordedAt.UTC()
	return r, nil
}

// likePattern matches s anywhere, with LIKE's wildcards taken literally.
func likePattern(s string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s) + "%"
}

func (d directory) ListIncomes(ctx context.Context, q contracts.IncomeQuery) ([]contracts.IncomeRecord, error) {
	var status *string
	if q.SplitStatus != "" {
		status = &q.SplitStatus
	}
	rows, err := database.FromContext(ctx, d.s.store.db).Query(ctx, `
		SELECT `+incomeRecordColumns+` FROM salary.incomes
		 WHERE ($1::uuid IS NULL OR user_id = $1)
		   AND ($2::timestamptz IS NULL OR paid_at >= $2)
		   AND ($3::timestamptz IS NULL OR paid_at < $3)
		   AND ($4::text IS NULL OR split_status = $4)
		   AND provider_reference ILIKE $5
		   AND ($6::uuid IS NULL OR id < $6)
		 ORDER BY id DESC LIMIT $7`, q.UserID, q.From, q.To, status, likePattern(q.Search), q.Before, q.Limit)
	if err != nil {
		return nil, fmt.Errorf("list incomes: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (contracts.IncomeRecord, error) { return scanIncomeRecord(row) })
	if err != nil {
		return nil, fmt.Errorf("list incomes: %w", err)
	}
	return out, nil
}

func (d directory) Income(ctx context.Context, id uuid.UUID) (contracts.IncomeRecord, error) {
	r, err := scanIncomeRecord(database.FromContext(ctx, d.s.store.db).QueryRow(ctx,
		`SELECT `+incomeRecordColumns+` FROM salary.incomes WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return contracts.IncomeRecord{}, contracts.ErrSalaryIncomeNotFound
	}
	if err != nil {
		return contracts.IncomeRecord{}, fmt.Errorf("get income: %w", err)
	}
	return r, nil
}
