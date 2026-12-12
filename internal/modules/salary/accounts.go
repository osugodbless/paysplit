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
	return &contracts.SalaryIncome{ID: in.ID, UserID: in.UserID, Amount: in.Amount, Reference: in.Reference,
		PaidAt: in.PaidAt.UTC(), JournalID: in.JournalID, RecordedAt: in.CreatedAt.UTC()}, nil
}
