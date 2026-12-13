package ledger

import (
	"context"
	"encoding/json"
	"errors"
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

const accountColumns = `id, owner_id, kind, name, currency, allow_negative, balance, created_at`

func scanAccount(row pgx.Row) (contracts.LedgerAccount, error) {
	var a contracts.LedgerAccount
	err := row.Scan(&a.ID, &a.OwnerID, &a.Kind, &a.Name, &a.Currency, &a.AllowNegative, &a.Balance, &a.CreatedAt)
	return a, err
}

func (s *store) insertAccount(ctx context.Context, a contracts.LedgerAccount) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO ledger.accounts (id, owner_id, kind, name, allow_negative, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, a.ID, a.OwnerID, a.Kind, a.Name, a.AllowNegative, a.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert ledger account: %w", err)
	}
	return nil
}

// systemAccount creates the system account of the kind if there is none
// and returns it.
func (s *store) systemAccount(ctx context.Context, id uuid.UUID, kind string, at time.Time) (contracts.LedgerAccount, error) {
	q := database.FromContext(ctx, s.db)
	if _, err := q.Exec(ctx, `
		INSERT INTO ledger.accounts (id, owner_id, kind, name, allow_negative, created_at)
		VALUES ($1, NULL, $2, $2, true, $3)
		ON CONFLICT (kind) WHERE owner_id IS NULL DO NOTHING`, id, kind, at); err != nil {
		return contracts.LedgerAccount{}, fmt.Errorf("open system account: %w", err)
	}
	a, err := scanAccount(q.QueryRow(ctx, `SELECT `+accountColumns+` FROM ledger.accounts WHERE kind = $1 AND owner_id IS NULL`, kind))
	if err != nil {
		return contracts.LedgerAccount{}, fmt.Errorf("read system account: %w", err)
	}
	return a, nil
}

func (s *store) account(ctx context.Context, id uuid.UUID) (contracts.LedgerAccount, error) {
	a, err := scanAccount(database.FromContext(ctx, s.db).QueryRow(ctx,
		`SELECT `+accountColumns+` FROM ledger.accounts WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return a, contracts.ErrLedgerAccountNotFound
	}
	if err != nil {
		return a, fmt.Errorf("read ledger account: %w", err)
	}
	return a, nil
}

// lockAccounts locks the accounts in id order, so concurrent posts never
// deadlock, and returns them by id.
func (s *store) lockAccounts(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]contracts.LedgerAccount, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx,
		`SELECT `+accountColumns+` FROM ledger.accounts WHERE id = ANY($1) ORDER BY id FOR UPDATE`, ids)
	if err != nil {
		return nil, fmt.Errorf("lock ledger accounts: %w", err)
	}
	defer rows.Close()
	out := make(map[uuid.UUID]contracts.LedgerAccount, len(ids))
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, fmt.Errorf("lock ledger accounts: %w", err)
		}
		out[a.ID] = a
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lock ledger accounts: %w", err)
	}
	return out, nil
}

// insertJournal returns false, without failing the transaction, when the
// reference is taken.
func (s *store) insertJournal(ctx context.Context, j contracts.Journal) (bool, error) {
	meta, err := json.Marshal(nonNil(j.Metadata))
	if err != nil {
		return false, fmt.Errorf("encode journal metadata: %w", err)
	}
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO ledger.journals (id, reference, kind, description, metadata, reverses_id, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (reference) DO NOTHING`,
		j.ID, j.Reference, j.Kind, j.Description, meta, j.ReversesID, j.CreatedAt)
	if err != nil {
		return false, fmt.Errorf("insert journal: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (s *store) insertEntries(ctx context.Context, entries []contracts.LedgerEntry) error {
	q := database.FromContext(ctx, s.db)
	for _, e := range entries {
		if _, err := q.Exec(ctx, `
			INSERT INTO ledger.entries (id, journal_id, account_id, amount, balance, created_at)
			VALUES ($1, $2, $3, $4, $5, $6)`, e.ID, e.JournalID, e.AccountID, e.Amount, e.Balance, e.CreatedAt); err != nil {
			return fmt.Errorf("insert ledger entry: %w", err)
		}
		if _, err := q.Exec(ctx, `UPDATE ledger.accounts SET balance = $2 WHERE id = $1`, e.AccountID, e.Balance); err != nil {
			return fmt.Errorf("update ledger balance: %w", err)
		}
	}
	return nil
}

const journalColumns = `id, reference, kind, description, metadata, reverses_id, created_at`

// journal reads a journal and its entries by a constant column.
func (s *store) journal(ctx context.Context, column string, value any) (contracts.Journal, error) {
	q := database.FromContext(ctx, s.db)
	var (
		j    contracts.Journal
		meta []byte
	)
	err := q.QueryRow(ctx, `SELECT `+journalColumns+` FROM ledger.journals WHERE `+column+` = $1`, value).Scan(
		&j.ID, &j.Reference, &j.Kind, &j.Description, &meta, &j.ReversesID, &j.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return j, contracts.ErrJournalNotFound
	}
	if err != nil {
		return j, fmt.Errorf("read journal: %w", err)
	}
	if err := json.Unmarshal(meta, &j.Metadata); err != nil {
		return j, fmt.Errorf("decode journal metadata: %w", err)
	}
	rows, err := q.Query(ctx, `
		SELECT id, journal_id, account_id, amount, balance, created_at
		  FROM ledger.entries WHERE journal_id = $1 ORDER BY account_id`, j.ID)
	if err != nil {
		return j, fmt.Errorf("read journal entries: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var e contracts.LedgerEntry
		if err := rows.Scan(&e.ID, &e.JournalID, &e.AccountID, &e.Amount, &e.Balance, &e.CreatedAt); err != nil {
			return j, fmt.Errorf("read journal entries: %w", err)
		}
		e.JournalKind, e.JournalReference, e.JournalDescription = j.Kind, j.Reference, j.Description
		j.Entries = append(j.Entries, e)
	}
	if err := rows.Err(); err != nil {
		return j, fmt.Errorf("read journal entries: %w", err)
	}
	return j, nil
}

func (s *store) journalEntries(ctx context.Context, journalIDs []uuid.UUID) ([]contracts.LedgerEntry, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT e.id, e.journal_id, e.account_id, e.amount, e.balance, e.created_at, j.kind, j.reference, j.description
		  FROM ledger.entries e JOIN ledger.journals j ON j.id = e.journal_id
		 WHERE e.journal_id = ANY($1)`, journalIDs)
	if err != nil {
		return nil, fmt.Errorf("read journal entries: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (contracts.LedgerEntry, error) {
		var e contracts.LedgerEntry
		err := r.Scan(&e.ID, &e.JournalID, &e.AccountID, &e.Amount, &e.Balance, &e.CreatedAt, &e.JournalKind,
			&e.JournalReference, &e.JournalDescription)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("read journal entries: %w", err)
	}
	return out, nil
}

func (s *store) entries(ctx context.Context, accountID uuid.UUID, before *uuid.UUID, limit int) ([]contracts.LedgerEntry, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT e.id, e.journal_id, e.account_id, e.amount, e.balance, e.created_at, j.kind, j.reference, j.description
		  FROM ledger.entries e JOIN ledger.journals j ON j.id = e.journal_id
		 WHERE e.account_id = $1
		   AND ($2::uuid IS NULL OR (e.created_at, e.id) < (SELECT created_at, id FROM ledger.entries WHERE id = $2))
		 ORDER BY e.created_at DESC, e.id DESC
		 LIMIT $3`, accountID, before, limit)
	if err != nil {
		return nil, fmt.Errorf("list ledger entries: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (contracts.LedgerEntry, error) {
		var e contracts.LedgerEntry
		err := r.Scan(&e.ID, &e.JournalID, &e.AccountID, &e.Amount, &e.Balance, &e.CreatedAt,
			&e.JournalKind, &e.JournalReference, &e.JournalDescription)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("list ledger entries: %w", err)
	}
	return out, nil
}

func (s *store) totals(ctx context.Context, accountID uuid.UUID) (contracts.AccountTotals, error) {
	var t contracts.AccountTotals
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT COALESCE(sum(e.amount), 0),
		       COALESCE(sum(e.amount) FILTER (WHERE e.amount > 0 AND j.kind <> $2), 0),
		       COALESCE(-sum(e.amount) FILTER (WHERE e.amount < 0 AND j.kind <> $2), 0),
		       COALESCE(sum(e.amount) FILTER (WHERE e.amount > 0 AND j.kind = $2), 0),
		       COALESCE(-sum(e.amount) FILTER (WHERE e.amount < 0 AND j.kind = $2), 0)
		  FROM ledger.entries e JOIN ledger.journals j ON j.id = e.journal_id
		 WHERE e.account_id = $1`, accountID, kindReversal).
		Scan(&t.Balance, &t.In, &t.Out, &t.ReversalIn, &t.ReversalOut)
	if err != nil {
		return t, fmt.Errorf("ledger totals: %w", err)
	}
	return t, nil
}

func nonNil(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}
