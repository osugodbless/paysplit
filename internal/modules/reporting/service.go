package reporting

import (
	"context"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	defaultPage = 20
	maxPage     = 100
	maxSearch   = 100
	maxName     = 200
)

type Service struct {
	store *store
	clock contracts.Clock
	ids   contracts.IDGenerator
}

// Record adds e to the history, in the caller's unit of work. A source
// already recorded keeps its row.
func (s *Service) Record(ctx context.Context, e contracts.HistoryEntry) error {
	if err := valid(e); err != nil {
		return fmt.Errorf("record transaction: %w", err)
	}
	id, err := s.ids()
	if err != nil {
		return fmt.Errorf("transaction id: %w", err)
	}
	e.SourceName, e.DestinationName = clip(e.SourceName, maxName), clip(e.DestinationName, maxName)
	e.Description = clip(e.Description, 300)
	e.OccurredAt = e.OccurredAt.UTC().Truncate(time.Microsecond)
	return s.store.insert(ctx, row{HistoryEntry: e, ID: id, UpdatedAt: s.now()})
}

// Progress moves a recorded source forward; see contracts.TransactionRecorder.
func (s *Service) Progress(ctx context.Context, source contracts.TransactionSource, sourceID uuid.UUID,
	status contracts.TransactionStatus, reference string) error {
	if !statuses[status] {
		return fmt.Errorf("progress transaction: %w: unknown status %q", contracts.ErrInvalidInput, status)
	}
	return s.store.progress(ctx, source, sourceID, status, reference, s.now())
}

// List returns a page of the user's history, newest first.
func (s *Service) List(ctx context.Context, userID uuid.UUID, f contracts.TransactionFilter) (contracts.TransactionListResponse, error) {
	if f.Limit < 1 || f.Limit > maxPage {
		f.Limit = defaultPage
	}
	limit := f.Limit
	f.Limit++
	rows, err := s.store.list(ctx, userID, f)
	if err != nil {
		return contracts.TransactionListResponse{}, err
	}
	out := contracts.TransactionListResponse{Transactions: make([]contracts.TransactionResponse, 0, min(len(rows), limit))}
	for i, r := range rows {
		if i == limit {
			out.NextBefore = &rows[i-1].ID
			break
		}
		out.Transactions = append(out.Transactions, r.response())
	}
	return out, nil
}

var (
	types = map[contracts.TransactionType]bool{contracts.TransactionSalaryReceived: true,
		contracts.TransactionWalletAllocation: true, contracts.TransactionBeneficiaryTransfer: true}
	statuses = map[contracts.TransactionStatus]bool{contracts.TransactionPending: true, contracts.TransactionRetrying: true,
		contracts.TransactionSuccessful: true, contracts.TransactionFailed: true, contracts.TransactionReversed: true}
	sources = map[contracts.TransactionSource]bool{contracts.SourceSalaryIncome: true, contracts.SourceSplitItem: true}
)

func valid(e contracts.HistoryEntry) error {
	switch {
	case e.UserID == uuid.Nil || e.SourceID == uuid.Nil:
		return fmt.Errorf("%w: user and source id are required", contracts.ErrInvalidInput)
	case !sources[e.Source] || !types[e.Type] || !statuses[e.Status]:
		return fmt.Errorf("%w: unknown source, type or status", contracts.ErrInvalidInput)
	case e.Amount <= 0:
		return fmt.Errorf("%w: amount must be more than zero", contracts.ErrInvalidInput)
	case e.Reference == "" || len(e.Reference) > maxName || e.Description == "" || e.SourceName == "" || e.DestinationName == "":
		return fmt.Errorf("%w: reference, description, source and destination names are required", contracts.ErrInvalidInput)
	case e.OccurredAt.IsZero():
		return fmt.Errorf("%w: occurred_at is required", contracts.ErrInvalidInput)
	}
	switch e.DestinationType {
	case contracts.DestinationSalaryAccount:
		if e.DestinationID != nil {
			return fmt.Errorf("%w: the salary account has no destination id", contracts.ErrInvalidInput)
		}
	case contracts.DestinationWallet, contracts.DestinationBeneficiary:
		if e.DestinationID == nil {
			return fmt.Errorf("%w: a wallet or beneficiary needs its id", contracts.ErrInvalidInput)
		}
	default:
		return fmt.Errorf("%w: unknown destination type %q", contracts.ErrInvalidInput, e.DestinationType)
	}
	return nil
}

// clip shortens s to at most n runes.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func (s *Service) now() time.Time { return s.clock.Now().UTC().Truncate(time.Microsecond) }
