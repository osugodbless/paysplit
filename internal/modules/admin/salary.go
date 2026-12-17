package admin

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func customerRef(id uuid.UUID, c contracts.Customer) contracts.AdminCustomerRef {
	return contracts.AdminCustomerRef{ID: id, FirstName: c.FirstName, LastName: c.LastName, Email: c.Email}
}

// SalaryTransactions lists receipts across customers with one lookup each
// for their owners and their runs.
func (s *Service) SalaryTransactions(ctx context.Context, q contracts.IncomeQuery) (contracts.AdminSalaryTransactionList, error) {
	limit := q.Limit
	q.Limit++
	found, err := s.incomes.ListIncomes(ctx, q)
	if err != nil {
		return contracts.AdminSalaryTransactionList{}, fmt.Errorf("admin salary transactions: %w", err)
	}
	out := contracts.AdminSalaryTransactionList{Transactions: []contracts.AdminSalaryTransaction{}}
	if len(found) > limit {
		found = found[:limit]
		next := found[limit-1].ID
		out.NextBefore = &next
	}
	ids := make([]uuid.UUID, 0, len(found))
	var users []uuid.UUID
	for _, r := range found {
		ids = append(ids, r.ID)
		users = append(users, r.UserID)
	}
	owners, err := s.customers.CustomersByID(ctx, users)
	if err != nil {
		return contracts.AdminSalaryTransactionList{}, fmt.Errorf("admin salary transactions: %w", err)
	}
	runs, err := s.runs.RunsForIncomes(ctx, ids)
	if err != nil {
		return contracts.AdminSalaryTransactionList{}, fmt.Errorf("admin salary transactions: %w", err)
	}
	for _, r := range found {
		tx := contracts.AdminSalaryTransaction{ID: r.ID, Customer: customerRef(r.UserID, owners[r.UserID]), Amount: r.Amount,
			Reference: r.Reference, PaidAt: r.PaidAt, RecordedAt: r.RecordedAt, SplitStatus: r.SplitStatus}
		if run, ok := runs[r.ID]; ok {
			tx.Split = &run
		}
		out.Transactions = append(out.Transactions, tx)
	}
	return out, nil
}

func (s *Service) SalaryTransaction(ctx context.Context, id uuid.UUID) (contracts.AdminSalaryTransactionDetail, error) {
	r, err := s.incomes.Income(ctx, id)
	if err != nil {
		return contracts.AdminSalaryTransactionDetail{}, fmt.Errorf("admin salary transaction: %w", err)
	}
	owners, err := s.customers.CustomersByID(ctx, []uuid.UUID{r.UserID})
	if err != nil {
		return contracts.AdminSalaryTransactionDetail{}, fmt.Errorf("admin salary transaction: %w", err)
	}
	run, err := s.runs.RunForIncome(ctx, id)
	if err != nil {
		return contracts.AdminSalaryTransactionDetail{}, fmt.Errorf("admin salary transaction: %w", err)
	}
	return contracts.AdminSalaryTransactionDetail{ID: r.ID, Customer: customerRef(r.UserID, owners[r.UserID]), Amount: r.Amount,
		Reference: r.Reference, ProviderTransactionID: r.ProviderTransactionID, Channel: r.Channel, PaidAt: r.PaidAt,
		RecordedAt: r.RecordedAt, SplitStatus: r.SplitStatus, Split: run}, nil
}
