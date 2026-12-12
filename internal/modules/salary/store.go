package salary

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

type account struct {
	UserID        uuid.UUID
	Status        contracts.SalaryAccountStatus
	CustomerCode  *string
	ProviderID    *int64
	AccountNumber *string
	AccountName   *string
	BankName      *string
	LedgerID      *uuid.UUID
	Reason        string
	Attempts      int
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

type store struct {
	db database.Querier
}

// lockUser serializes one user's salary account changes until the
// transaction ends; it works before the row exists.
func (s *store) lockUser(ctx context.Context, userID uuid.UUID) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('salary:' || $1::text, 0))`, userID); err != nil {
		return fmt.Errorf("lock user salary account: %w", err)
	}
	return nil
}

// get returns the user's account, or a not-started one if there is none.
func (s *store) get(ctx context.Context, userID uuid.UUID) (account, error) {
	a := account{UserID: userID}
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT status, customer_code, provider_account_id, account_number, account_name, bank_name, ledger_account_id,
		       failure_reason, attempts, created_at, updated_at
		  FROM salary.accounts WHERE user_id = $1`, userID).Scan(&a.Status, &a.CustomerCode, &a.ProviderID,
		&a.AccountNumber, &a.AccountName, &a.BankName, &a.LedgerID, &a.Reason, &a.Attempts, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		a.Status = contracts.SalaryAccountNotStarted
		return a, nil
	}
	if err != nil {
		return account{}, fmt.Errorf("get salary account: %w", err)
	}
	return a, nil
}

func (s *store) save(ctx context.Context, a account) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO salary.accounts (user_id, status, customer_code, provider_account_id, account_number, account_name,
		                             bank_name, ledger_account_id, failure_reason, attempts, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (user_id) DO UPDATE SET status = $2, customer_code = $3, provider_account_id = $4,
		       account_number = $5, account_name = $6, bank_name = $7, ledger_account_id = $8, failure_reason = $9,
		       attempts = $10, updated_at = $12`,
		a.UserID, a.Status, a.CustomerCode, a.ProviderID, a.AccountNumber, a.AccountName, a.BankName, a.LedgerID,
		a.Reason, a.Attempts, a.CreatedAt, a.UpdatedAt); err != nil {
		return fmt.Errorf("save salary account: %w", err)
	}
	return nil
}
