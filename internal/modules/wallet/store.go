package wallet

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

const walletColumns = `id, user_id, name, category, target_amount, description, ledger_account_id, created_at, updated_at`

func scanWallet(row pgx.Row) (contracts.Wallet, error) {
	var w contracts.Wallet
	err := row.Scan(&w.ID, &w.UserID, &w.Name, &w.Category, &w.TargetAmount, &w.Description, &w.LedgerAccountID, &w.CreatedAt, &w.UpdatedAt)
	return w, err
}

// lockUser serializes wallet changes for one user until the transaction
// ends, so the wallet limit holds under concurrent creates.
func (s *store) lockUser(ctx context.Context, userID uuid.UUID) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('wallet:' || $1::text, 0))`, userID); err != nil {
		return fmt.Errorf("lock user wallets: %w", err)
	}
	return nil
}

func (s *store) countLive(ctx context.Context, userID uuid.UUID) (int, error) {
	var n int
	if err := database.FromContext(ctx, s.db).QueryRow(ctx,
		`SELECT count(*) FROM wallet.wallets WHERE user_id = $1 AND deleted_at IS NULL`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count wallets: %w", err)
	}
	return n, nil
}

func (s *store) insert(ctx context.Context, w contracts.Wallet) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO wallet.wallets (`+walletColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		w.ID, w.UserID, w.Name, w.Category, w.TargetAmount, w.Description, w.LedgerAccountID, w.CreatedAt, w.UpdatedAt)
	return nameTaken(err, "insert wallet")
}

// get returns the user's live wallet; lock holds it until the
// transaction ends.
func (s *store) get(ctx context.Context, userID, id uuid.UUID, lock bool) (contracts.Wallet, error) {
	q := `SELECT ` + walletColumns + ` FROM wallet.wallets WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL`
	if lock {
		q += ` FOR UPDATE`
	}
	w, err := scanWallet(database.FromContext(ctx, s.db).QueryRow(ctx, q, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return w, contracts.ErrWalletNotFound
	}
	if err != nil {
		return w, fmt.Errorf("get wallet: %w", err)
	}
	return w, nil
}

func (s *store) list(ctx context.Context, userID uuid.UUID) ([]contracts.Wallet, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT `+walletColumns+` FROM wallet.wallets
		 WHERE user_id = $1 AND deleted_at IS NULL ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list wallets: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (contracts.Wallet, error) { return scanWallet(r) })
	if err != nil {
		return nil, fmt.Errorf("list wallets: %w", err)
	}
	return out, nil
}

func (s *store) update(ctx context.Context, w contracts.Wallet) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE wallet.wallets
		   SET name = $2, category = $3, target_amount = $4, description = $5, updated_at = $6
		 WHERE id = $1`, w.ID, w.Name, w.Category, w.TargetAmount, w.Description, w.UpdatedAt)
	return nameTaken(err, "update wallet")
}

func (s *store) softDelete(ctx context.Context, id uuid.UUID, at time.Time) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx,
		`UPDATE wallet.wallets SET deleted_at = $2, updated_at = $2 WHERE id = $1`, id, at); err != nil {
		return fmt.Errorf("delete wallet: %w", err)
	}
	return nil
}

func nameTaken(err error, op string) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == pgerrcode.UniqueViolation && pg.ConstraintName == "wallets_user_name_key" {
		return contracts.ErrWalletNameTaken
	}
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	return nil
}
