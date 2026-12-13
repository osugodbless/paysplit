package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Ledger is the double-entry record of every money movement. Amounts are
// signed kobo; a user account's balance is what PaySplit holds for the user.
// Every method joins the unit of work in ctx.
type Ledger interface {
	// OpenAccount creates a user account; it starts at zero.
	OpenAccount(ctx context.Context, in OpenAccountInput) (LedgerAccount, error)
	// SystemAccount returns the system account of the kind, creating it
	// on first use. System accounts may go negative.
	SystemAccount(ctx context.Context, kind string) (LedgerAccount, error)
	Account(ctx context.Context, id uuid.UUID) (LedgerAccount, error)
	// Post records a journal. Posting a reference again with the same
	// entries returns the first journal; with different entries it returns
	// ErrJournalConflict. A user account that would go negative fails the
	// whole journal with ErrInsufficientFunds.
	Post(ctx context.Context, in PostJournal) (Journal, error)
	// Reverse posts the opposite of a journal under a new reference. A
	// journal is reversed at most once: ErrJournalAlreadyReversed.
	Reverse(ctx context.Context, journalID uuid.UUID, reference, description string) (Journal, error)
	// Journal returns a journal with its entries, or ErrJournalNotFound.
	Journal(ctx context.Context, id uuid.UUID) (Journal, error)
	// JournalEntries returns every entry of the journals named, in no set
	// order. Unknown ids add nothing.
	JournalEntries(ctx context.Context, journalIDs []uuid.UUID) ([]LedgerEntry, error)
	// Entries lists an account's entries, newest first, before the cursor
	// entry when one is given.
	Entries(ctx context.Context, accountID uuid.UUID, before *uuid.UUID, limit int) ([]LedgerEntry, error)
	// Totals sums an account's entries in one snapshot.
	Totals(ctx context.Context, accountID uuid.UUID) (AccountTotals, error)
}

// AccountTotals splits an account's movements by direction, keeping
// reversal journals apart so callers can net them against what they undo.
// Balance = In - Out + ReversalIn - ReversalOut. All values are kobo.
type AccountTotals struct {
	Balance     int64
	In          int64
	Out         int64
	ReversalIn  int64
	ReversalOut int64
}

// System account kinds.
const (
	// AccountExternalFunding is the other side of money arriving from
	// outside, such as salary deposits.
	AccountExternalFunding = "external_funding"
	// AccountExternalPayout receives money paid out to beneficiaries.
	AccountExternalPayout = "external_payout"
)

type OpenAccountInput struct {
	OwnerID uuid.UUID
	// Kind names what the account is for, such as "salary" or "wallet".
	Kind string
	Name string
}

type LedgerAccount struct {
	ID            uuid.UUID
	OwnerID       *uuid.UUID
	Kind          string
	Name          string
	Currency      string
	AllowNegative bool
	Balance       int64
	CreatedAt     time.Time
}

type PostJournal struct {
	// Reference is unique per business event, such as "salary:<payment id>".
	Reference   string
	Kind        string
	Description string
	Metadata    map[string]string
	Entries     []PostEntry
}

type PostEntry struct {
	AccountID uuid.UUID
	// Amount is signed kobo: positive adds to the account's balance.
	Amount int64
}

type Journal struct {
	ID          uuid.UUID
	Reference   string
	Kind        string
	Description string
	Metadata    map[string]string
	ReversesID  *uuid.UUID
	CreatedAt   time.Time
	Entries     []LedgerEntry
}

type LedgerEntry struct {
	ID        uuid.UUID
	JournalID uuid.UUID
	AccountID uuid.UUID
	Amount    int64
	// Balance is the account's balance after this entry.
	Balance   int64
	CreatedAt time.Time
	// Set by Entries: the journal's kind, reference and description.
	JournalKind        string
	JournalReference   string
	JournalDescription string
}

var (
	ErrInsufficientFunds = NewError(ErrBusinessRule, "insufficient_funds",
		"the balance is too low for this")
	ErrJournalConflict = NewError(ErrConflict, "journal_reference_conflict",
		"this reference was already posted with different entries")
	ErrJournalAlreadyReversed = NewError(ErrConflict, "journal_already_reversed",
		"this transaction was already reversed")
	ErrLedgerAccountNotFound = NewError(ErrNotFound, "ledger_account_not_found",
		"ledger account not found")
	ErrJournalNotFound = NewError(ErrNotFound, "journal_not_found", "journal not found")
)
