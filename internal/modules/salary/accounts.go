package salary

import (
	"context"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

type accounts struct{ s *Service }

func (a accounts) Account(ctx context.Context, userID uuid.UUID) (contracts.SalaryAccountResponse, error) {
	return a.s.Get(ctx, userID)
}

func (a accounts) IncomeByReference(ctx context.Context, reference string) (*contracts.SalaryIncome, error) {
	in, err := a.s.store.incomeByReference(ctx, reference)
	if err != nil || in == nil {
		return nil, err
	}
	out := in.contract()
	return &out, nil
}

func (in income) contract() contracts.SalaryIncome {
	return contracts.SalaryIncome{ID: in.ID, UserID: in.UserID, Amount: in.Amount, Reference: in.Reference,
		PaidAt: in.PaidAt.UTC(), JournalID: in.JournalID, RecordedAt: in.CreatedAt.UTC()}
}

// incomes lets a split run take an income inside its unit of work.
type incomes struct{ s *Service }

func (i incomes) LockIncome(ctx context.Context, userID, incomeID uuid.UUID) (contracts.SplitIncome, error) {
	in, split, ledgerID, err := i.s.store.lockIncome(ctx, userID, incomeID)
	if err != nil {
		return contracts.SplitIncome{}, err
	}
	return contracts.SplitIncome{Income: in.contract(), SalaryLedgerAccountID: ledgerID, Split: split}, nil
}

func (i incomes) MarkSplit(ctx context.Context, incomeID uuid.UUID) error {
	return i.s.store.markSplit(ctx, incomeID)
}
