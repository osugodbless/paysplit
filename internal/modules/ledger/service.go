package ledger

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	// maxEntries and maxAmount keep every sum far inside int64.
	maxEntries = 64
	// maxAmount is ₦10 trillion in kobo.
	maxAmount     = 1_000_000_000_000_000
	maxReference  = 200
	maxDescriptor = 500
	maxEntryPage  = 100
	kindReversal  = "reversal"
)

var kindRX = regexp.MustCompile(`^[a-z][a-z_]{0,39}$`)

// errInvalidJournal marks a journal the caller built wrongly: a bug, not
// user input.
var errInvalidJournal = errors.New("invalid ledger journal")

// Service is the contracts.Ledger.
type Service struct {
	store *store
	uow   contracts.UnitOfWork
	clock contracts.Clock
	newID contracts.IDGenerator
}

var _ contracts.Ledger = (*Service)(nil)

func (s *Service) OpenAccount(ctx context.Context, in contracts.OpenAccountInput) (contracts.LedgerAccount, error) {
	if in.OwnerID == uuid.Nil || !kindRX.MatchString(in.Kind) || in.Name == "" || utf8.RuneCountInString(in.Name) > 100 {
		return contracts.LedgerAccount{}, fmt.Errorf("%w: account needs an owner, a snake_case kind and a name", errInvalidJournal)
	}
	id, err := s.newID()
	if err != nil {
		return contracts.LedgerAccount{}, fmt.Errorf("open ledger account: %w", err)
	}
	owner := in.OwnerID
	a := contracts.LedgerAccount{ID: id, OwnerID: &owner, Kind: in.Kind, Name: in.Name, Currency: "NGN",
		CreatedAt: s.clock.Now().UTC()}
	if err := s.store.insertAccount(ctx, a); err != nil {
		return contracts.LedgerAccount{}, fmt.Errorf("open ledger account: %w", err)
	}
	return a, nil
}

func (s *Service) SystemAccount(ctx context.Context, kind string) (contracts.LedgerAccount, error) {
	if !kindRX.MatchString(kind) {
		return contracts.LedgerAccount{}, fmt.Errorf("%w: system account kind %q", errInvalidJournal, kind)
	}
	id, err := s.newID()
	if err != nil {
		return contracts.LedgerAccount{}, fmt.Errorf("system account: %w", err)
	}
	return s.store.systemAccount(ctx, id, kind, s.clock.Now().UTC())
}

func (s *Service) Account(ctx context.Context, id uuid.UUID) (contracts.LedgerAccount, error) {
	return s.store.account(ctx, id)
}

func (s *Service) Post(ctx context.Context, in contracts.PostJournal) (contracts.Journal, error) {
	return s.post(ctx, in, nil)
}

func (s *Service) post(ctx context.Context, in contracts.PostJournal, reverses *uuid.UUID) (contracts.Journal, error) {
	if err := validate(in); err != nil {
		return contracts.Journal{}, err
	}
	var out contracts.Journal
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if existing, err := s.store.journal(ctx, "reference", in.Reference); err == nil {
			out, err = sameJournal(existing, in, reverses)
			return err
		} else if !errors.Is(err, contracts.ErrJournalNotFound) {
			return err
		}

		ids := make([]uuid.UUID, len(in.Entries))
		for i, e := range in.Entries {
			ids[i] = e.AccountID
		}
		slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
		accounts, err := s.store.lockAccounts(ctx, ids)
		if err != nil {
			return err
		}
		if len(accounts) != len(ids) {
			return contracts.ErrLedgerAccountNotFound
		}
		currency := accounts[ids[0]].Currency
		now := s.clock.Now().UTC()
		journalID, err := s.newID()
		if err != nil {
			return err
		}
		entries := make([]contracts.LedgerEntry, 0, len(in.Entries))
		for _, e := range in.Entries {
			a := accounts[e.AccountID]
			if a.Currency != currency {
				return fmt.Errorf("%w: entries in %s and %s", errInvalidJournal, currency, a.Currency)
			}
			balance := a.Balance + e.Amount
			if !a.AllowNegative && balance < 0 {
				return contracts.ErrInsufficientFunds
			}
			id, err := s.newID()
			if err != nil {
				return err
			}
			entries = append(entries, contracts.LedgerEntry{ID: id, JournalID: journalID, AccountID: e.AccountID,
				Amount: e.Amount, Balance: balance, CreatedAt: now})
		}

		j := contracts.Journal{ID: journalID, Reference: in.Reference, Kind: in.Kind, Description: in.Description,
			Metadata: nonNil(in.Metadata), ReversesID: reverses, CreatedAt: now}
		inserted, err := s.store.insertJournal(ctx, j)
		if err != nil {
			return err
		}
		if !inserted {
			// Posted concurrently under the same reference; that post has
			// committed, since the insert waited for it.
			existing, err := s.store.journal(ctx, "reference", in.Reference)
			if err != nil {
				return err
			}
			out, err = sameJournal(existing, in, reverses)
			return err
		}
		if err := s.store.insertEntries(ctx, entries); err != nil {
			return err
		}
		slices.SortFunc(entries, func(a, b contracts.LedgerEntry) int {
			return strings.Compare(a.AccountID.String(), b.AccountID.String())
		})
		for i := range entries {
			entries[i].JournalKind, entries[i].JournalReference, entries[i].JournalDescription = j.Kind, j.Reference, j.Description
		}
		j.Entries = entries
		out = j
		return nil
	})
	if err != nil {
		return contracts.Journal{}, fmt.Errorf("post journal %s: %w", in.Reference, err)
	}
	return out, nil
}

func (s *Service) Reverse(ctx context.Context, journalID uuid.UUID, reference, description string) (contracts.Journal, error) {
	var out contracts.Journal
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		orig, err := s.store.journal(ctx, "id", journalID)
		if err != nil {
			return err
		}
		ids := make([]uuid.UUID, len(orig.Entries))
		entries := make([]contracts.PostEntry, len(orig.Entries))
		for i, e := range orig.Entries {
			ids[i] = e.AccountID
			entries[i] = contracts.PostEntry{AccountID: e.AccountID, Amount: -e.Amount}
		}
		// Every reversal of this journal locks the same accounts, so the
		// check below sees any reversal that committed first.
		slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
		if _, err := s.store.lockAccounts(ctx, ids); err != nil {
			return err
		}
		if prior, err := s.store.journal(ctx, "reverses_id", journalID); err == nil {
			if prior.Reference == reference {
				out = prior
				return nil
			}
			return contracts.ErrJournalAlreadyReversed
		} else if !errors.Is(err, contracts.ErrJournalNotFound) {
			return err
		}
		out, err = s.post(ctx, contracts.PostJournal{
			Reference: reference, Kind: kindReversal, Description: description,
			Metadata: map[string]string{"reverses_reference": orig.Reference}, Entries: entries,
		}, &orig.ID)
		return err
	})
	if err != nil {
		return contracts.Journal{}, fmt.Errorf("reverse journal %s: %w", journalID, err)
	}
	return out, nil
}

func (s *Service) Journal(ctx context.Context, id uuid.UUID) (contracts.Journal, error) {
	return s.store.journal(ctx, "id", id)
}

func (s *Service) JournalEntries(ctx context.Context, journalIDs []uuid.UUID) ([]contracts.LedgerEntry, error) {
	if len(journalIDs) == 0 {
		return nil, nil
	}
	return s.store.journalEntries(ctx, journalIDs)
}

func (s *Service) Entries(ctx context.Context, accountID uuid.UUID, before *uuid.UUID, limit int) ([]contracts.LedgerEntry, error) {
	if limit < 1 || limit > maxEntryPage {
		limit = maxEntryPage
	}
	return s.store.entries(ctx, accountID, before, limit)
}

func (s *Service) Totals(ctx context.Context, accountID uuid.UUID) (contracts.AccountTotals, error) {
	if _, err := s.store.account(ctx, accountID); err != nil {
		return contracts.AccountTotals{}, err
	}
	return s.store.totals(ctx, accountID)
}

func validate(in contracts.PostJournal) error {
	switch {
	case in.Reference == "" || len(in.Reference) > maxReference:
		return fmt.Errorf("%w: reference must be 1 to %d bytes", errInvalidJournal, maxReference)
	case !kindRX.MatchString(in.Kind):
		return fmt.Errorf("%w: kind %q is not snake_case", errInvalidJournal, in.Kind)
	case len(in.Description) > maxDescriptor:
		return fmt.Errorf("%w: description over %d bytes", errInvalidJournal, maxDescriptor)
	case len(in.Entries) < 2 || len(in.Entries) > maxEntries:
		return fmt.Errorf("%w: %d entries, want 2 to %d", errInvalidJournal, len(in.Entries), maxEntries)
	}
	var sum int64
	seen := make(map[uuid.UUID]bool, len(in.Entries))
	for _, e := range in.Entries {
		switch {
		case e.Amount == 0 || e.Amount > maxAmount || e.Amount < -maxAmount:
			return fmt.Errorf("%w: amount %d", errInvalidJournal, e.Amount)
		case seen[e.AccountID]:
			return fmt.Errorf("%w: account %s appears twice", errInvalidJournal, e.AccountID)
		}
		seen[e.AccountID] = true
		sum += e.Amount
	}
	if sum != 0 {
		return fmt.Errorf("%w: entries sum to %d, not 0", errInvalidJournal, sum)
	}
	return nil
}

// sameJournal returns existing when it records the same movement as in, and
// ErrJournalConflict when the reference was used for something else.
func sameJournal(existing contracts.Journal, in contracts.PostJournal, reverses *uuid.UUID) (contracts.Journal, error) {
	if existing.Kind != in.Kind || len(existing.Entries) != len(in.Entries) ||
		(existing.ReversesID == nil) != (reverses == nil) || (reverses != nil && *existing.ReversesID != *reverses) {
		return contracts.Journal{}, contracts.ErrJournalConflict
	}
	want := make(map[uuid.UUID]int64, len(in.Entries))
	for _, e := range in.Entries {
		want[e.AccountID] = e.Amount
	}
	for _, e := range existing.Entries {
		if amount, ok := want[e.AccountID]; !ok || amount != e.Amount {
			return contracts.Journal{}, contracts.ErrJournalConflict
		}
	}
	return existing, nil
}
