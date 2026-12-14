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
	// ClosedAt is set with the closed status.
	ClosedAt *time.Time
	// Deactivation at the provider, after the account closes.
	DeactivatedAt        *time.Time
	DeactivationError    string
	DeactivationAttempts int
	// NextDeactivationAt is when the worker next tries, or nil when it
	// has nothing to do.
	NextDeactivationAt *time.Time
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
		       failure_reason, attempts, created_at, updated_at, closed_at, deactivated_at, deactivation_error,
		       deactivation_attempts, next_deactivation_at
		  FROM salary.accounts WHERE user_id = $1`, userID).Scan(&a.Status, &a.CustomerCode, &a.ProviderID,
		&a.AccountNumber, &a.AccountName, &a.BankName, &a.LedgerID, &a.Reason, &a.Attempts, &a.CreatedAt, &a.UpdatedAt,
		&a.ClosedAt, &a.DeactivatedAt, &a.DeactivationError, &a.DeactivationAttempts, &a.NextDeactivationAt)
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
		                             bank_name, ledger_account_id, failure_reason, attempts, created_at, updated_at,
		                             closed_at, deactivated_at, deactivation_error, deactivation_attempts,
		                             next_deactivation_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
		ON CONFLICT (user_id) DO UPDATE SET status = $2, customer_code = $3, provider_account_id = $4,
		       account_number = $5, account_name = $6, bank_name = $7, ledger_account_id = $8, failure_reason = $9,
		       attempts = $10, updated_at = $12, closed_at = $13, deactivated_at = $14, deactivation_error = $15,
		       deactivation_attempts = $16, next_deactivation_at = $17`,
		a.UserID, a.Status, a.CustomerCode, a.ProviderID, a.AccountNumber, a.AccountName, a.BankName, a.LedgerID,
		a.Reason, a.Attempts, a.CreatedAt, a.UpdatedAt, a.ClosedAt, a.DeactivatedAt, a.DeactivationError,
		a.DeactivationAttempts, a.NextDeactivationAt); err != nil {
		return fmt.Errorf("save salary account: %w", err)
	}
	return nil
}

// byCustomer finds the account with the provider customer code that can
// take money: an active one, or a closed one that was active, since money
// can still arrive before the provider deactivates it.
func (s *store) byCustomer(ctx context.Context, code string) (account, error) {
	var userID uuid.UUID
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT user_id FROM salary.accounts
		 WHERE customer_code = $1 AND (status = 'active' OR status = 'closed' AND ledger_account_id IS NOT NULL)`,
		code).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return account{}, errUnknownAccount
	}
	if err != nil {
		return account{}, fmt.Errorf("find salary account by customer: %w", err)
	}
	return s.get(ctx, userID)
}

func (s *store) hasIncome(ctx context.Context, reference string) (bool, error) {
	var ok bool
	if err := database.FromContext(ctx, s.db).QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM salary.incomes WHERE provider_reference = $1)`, reference).Scan(&ok); err != nil {
		return false, fmt.Errorf("check income: %w", err)
	}
	return ok, nil
}

func (s *store) insertIncome(ctx context.Context, in income) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO salary.incomes (id, user_id, provider_reference, provider_transaction_id, amount, currency, channel,
		                            paid_at, journal_id, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		in.ID, in.UserID, in.Reference, in.TransactionID, in.Amount, in.Currency, in.Channel, in.PaidAt, in.JournalID,
		in.CreatedAt); err != nil {
		return fmt.Errorf("insert income: %w", err)
	}
	return nil
}

// incomeByReference returns the income recorded for a provider reference,
// or nil.
func (s *store) incomeByReference(ctx context.Context, reference string) (*income, error) {
	var in income
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT id, user_id, provider_reference, provider_transaction_id, amount, currency, channel, paid_at, journal_id, created_at
		  FROM salary.incomes WHERE provider_reference = $1`, reference).
		Scan(&in.ID, &in.UserID, &in.Reference, &in.TransactionID, &in.Amount, &in.Currency, &in.Channel, &in.PaidAt,
			&in.JournalID, &in.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("income by reference: %w", err)
	}
	return &in, nil
}

// lockIncome returns the user's income with the ledger account it was
// credited to, and locks it until the transaction ends.
func (s *store) lockIncome(ctx context.Context, userID, incomeID uuid.UUID) (income, bool, uuid.UUID, error) {
	var in income
	var split bool
	var ledgerID *uuid.UUID
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT i.id, i.user_id, i.provider_reference, i.provider_transaction_id, i.amount, i.currency, i.channel, i.paid_at,
		       i.journal_id, i.created_at, i.split_status = 'split', a.ledger_account_id
		  FROM salary.incomes i JOIN salary.accounts a ON a.user_id = i.user_id
		 WHERE i.id = $1 AND i.user_id = $2
		   FOR UPDATE OF i`, incomeID, userID).
		Scan(&in.ID, &in.UserID, &in.Reference, &in.TransactionID, &in.Amount, &in.Currency, &in.Channel, &in.PaidAt,
			&in.JournalID, &in.CreatedAt, &split, &ledgerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return income{}, false, uuid.Nil, contracts.ErrSalaryIncomeNotFound
	}
	if err != nil {
		return income{}, false, uuid.Nil, fmt.Errorf("lock income: %w", err)
	}
	if ledgerID == nil {
		return income{}, false, uuid.Nil, fmt.Errorf("lock income: salary account of income %s has no ledger account", incomeID)
	}
	return in, split, *ledgerID, nil
}

func (s *store) markSplit(ctx context.Context, incomeID uuid.UUID) error {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx,
		`UPDATE salary.incomes SET split_status = 'split' WHERE id = $1 AND split_status = 'unsplit'`, incomeID)
	if err != nil {
		return fmt.Errorf("mark income split: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrIncomeAlreadySplit
	}
	return nil
}

// unsplitIncomes returns up to limit of the user's unsplit incomes, oldest
// paid first, with the ledger account they were credited to.
func (s *store) unsplitIncomes(ctx context.Context, userID uuid.UUID, limit int) ([]income, uuid.UUID, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT i.id, i.user_id, i.provider_reference, i.provider_transaction_id, i.amount, i.currency, i.channel, i.paid_at,
		       i.journal_id, i.created_at, a.ledger_account_id
		  FROM salary.incomes i JOIN salary.accounts a ON a.user_id = i.user_id
		 WHERE i.user_id = $1 AND i.split_status = 'unsplit'
		 ORDER BY i.paid_at, i.id
		 LIMIT $2`, userID, limit)
	if err != nil {
		return nil, uuid.Nil, fmt.Errorf("unsplit incomes: %w", err)
	}
	defer rows.Close()
	var out []income
	var ledgerID *uuid.UUID
	for rows.Next() {
		var in income
		if err := rows.Scan(&in.ID, &in.UserID, &in.Reference, &in.TransactionID, &in.Amount, &in.Currency, &in.Channel,
			&in.PaidAt, &in.JournalID, &in.CreatedAt, &ledgerID); err != nil {
			return nil, uuid.Nil, fmt.Errorf("unsplit incomes: %w", err)
		}
		out = append(out, in)
	}
	if err := rows.Err(); err != nil {
		return nil, uuid.Nil, fmt.Errorf("unsplit incomes: %w", err)
	}
	if len(out) > 0 && ledgerID == nil {
		return nil, uuid.Nil, fmt.Errorf("unsplit incomes: salary account of user %s has no ledger account", userID)
	}
	if ledgerID == nil {
		return out, uuid.Nil, nil
	}
	return out, *ledgerID, nil
}

// unsplitCount counts the user's incomes no split run has taken.
func (s *store) unsplitCount(ctx context.Context, userID uuid.UUID) (int, error) {
	var n int
	if err := database.FromContext(ctx, s.db).QueryRow(ctx,
		`SELECT count(*) FROM salary.incomes WHERE user_id = $1 AND split_status = 'unsplit'`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count unsplit incomes: %w", err)
	}
	return n, nil
}

// deactivation is a closed account the worker has claimed.
type deactivation struct {
	UserID     uuid.UUID
	ProviderID int64
}

// claimDeactivations claims up to limit closed accounts due for
// deactivation, pushing their next try out by lease so that no other
// worker takes them meanwhile.
func (s *store) claimDeactivations(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]deactivation, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		UPDATE salary.accounts SET next_deactivation_at = $2
		 WHERE user_id IN (SELECT user_id FROM salary.accounts
		                    WHERE status = 'closed' AND deactivated_at IS NULL AND provider_account_id IS NOT NULL
		                      AND deactivation_error = '' AND next_deactivation_at <= $1
		                    ORDER BY next_deactivation_at, user_id
		                    LIMIT $3 FOR UPDATE SKIP LOCKED)
		RETURNING user_id, provider_account_id`, now, now.Add(lease), limit)
	if err != nil {
		return nil, fmt.Errorf("claim deactivations: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[deactivation])
	if err != nil {
		return nil, fmt.Errorf("claim deactivations: %w", err)
	}
	return out, nil
}
