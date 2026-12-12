package beneficiary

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

const columns = `id, user_id, name, category, bank_code, bank_name, account_number, account_name, recipient_code, narration, created_at, updated_at, deleted_at`

func scan(row pgx.Row) (contracts.Beneficiary, error) {
	var b contracts.Beneficiary
	err := row.Scan(&b.ID, &b.UserID, &b.Name, &b.Category, &b.BankCode, &b.BankName, &b.AccountNumber,
		&b.AccountName, &b.RecipientCode, &b.Narration, &b.CreatedAt, &b.UpdatedAt, &b.DeletedAt)
	return b, err
}

// lockUser serializes one user's beneficiary changes until the
// transaction ends, so the limit holds under concurrent creates.
func (s *store) lockUser(ctx context.Context, userID uuid.UUID) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('beneficiary:' || $1::text, 0))`, userID); err != nil {
		return fmt.Errorf("lock user beneficiaries: %w", err)
	}
	return nil
}

func (s *store) countLive(ctx context.Context, userID uuid.UUID) (int, error) {
	var n int
	if err := database.FromContext(ctx, s.db).QueryRow(ctx,
		`SELECT count(*) FROM beneficiary.beneficiaries WHERE user_id = $1 AND deleted_at IS NULL`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count beneficiaries: %w", err)
	}
	return n, nil
}

// accountTaken reports whether another live beneficiary of the user holds
// this bank account.
func (s *store) accountTaken(ctx context.Context, userID uuid.UUID, bankCode, accountNumber string, except uuid.UUID) (bool, error) {
	var taken bool
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM beneficiary.beneficiaries
		 WHERE user_id = $1 AND bank_code = $2 AND account_number = $3 AND id <> $4 AND deleted_at IS NULL)`,
		userID, bankCode, accountNumber, except).Scan(&taken)
	if err != nil {
		return false, fmt.Errorf("check beneficiary account: %w", err)
	}
	return taken, nil
}

func (s *store) insert(ctx context.Context, b contracts.Beneficiary) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO beneficiary.beneficiaries (`+columns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NULL)`,
		b.ID, b.UserID, b.Name, b.Category, b.BankCode, b.BankName, b.AccountNumber, b.AccountName,
		b.RecipientCode, b.Narration, b.CreatedAt, b.UpdatedAt)
	return mapUnique(err, "insert beneficiary")
}

// get returns the user's beneficiary. live leaves out deleted ones; lock
// holds the row until the transaction ends.
func (s *store) get(ctx context.Context, userID, id uuid.UUID, live, lock bool) (contracts.Beneficiary, error) {
	q := `SELECT ` + columns + ` FROM beneficiary.beneficiaries WHERE id = $1 AND user_id = $2`
	if live {
		q += ` AND deleted_at IS NULL`
	}
	if lock {
		q += ` FOR UPDATE`
	}
	b, err := scan(database.FromContext(ctx, s.db).QueryRow(ctx, q, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return b, contracts.ErrBeneficiaryNotFound
	}
	if err != nil {
		return b, fmt.Errorf("get beneficiary: %w", err)
	}
	return b, nil
}

func (s *store) list(ctx context.Context, userID uuid.UUID) ([]contracts.Beneficiary, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT `+columns+` FROM beneficiary.beneficiaries
		 WHERE user_id = $1 AND deleted_at IS NULL ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list beneficiaries: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (contracts.Beneficiary, error) { return scan(r) })
	if err != nil {
		return nil, fmt.Errorf("list beneficiaries: %w", err)
	}
	return out, nil
}

func (s *store) update(ctx context.Context, b contracts.Beneficiary) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE beneficiary.beneficiaries
		   SET name = $2, category = $3, bank_code = $4, bank_name = $5, account_number = $6,
		       account_name = $7, recipient_code = $8, narration = $9, updated_at = $10
		 WHERE id = $1`, b.ID, b.Name, b.Category, b.BankCode, b.BankName, b.AccountNumber,
		b.AccountName, b.RecipientCode, b.Narration, b.UpdatedAt)
	return mapUnique(err, "update beneficiary")
}

func (s *store) softDelete(ctx context.Context, id uuid.UUID, at time.Time) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx,
		`UPDATE beneficiary.beneficiaries SET deleted_at = $2, updated_at = $2 WHERE id = $1`, id, at); err != nil {
		return fmt.Errorf("delete beneficiary: %w", err)
	}
	return nil
}

func mapUnique(err error, op string) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == pgerrcode.UniqueViolation && pg.ConstraintName == "beneficiaries_user_account_key" {
		return contracts.ErrBeneficiaryExists
	}
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	return nil
}
