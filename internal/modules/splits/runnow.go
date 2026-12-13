package splits

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

// PreviewRunNow shows what splitting each of the user's unsplit incomes on
// its own would do now, oldest first. Nothing changes.
func (s *Service) PreviewRunNow(ctx context.Context, userID uuid.UUID) (contracts.RunNowPreviewResponse, error) {
	out := contracts.RunNowPreviewResponse{Incomes: []contracts.UnsplitIncomePreview{}}
	if err := s.eligibility.RequireFinancial(ctx, userID); err != nil {
		return out, err
	}
	ins, err := s.incomes.UnsplitIncomes(ctx, userID, contracts.MaxRunNowIncomes+1)
	if err != nil {
		return out, err
	}
	if len(ins) == 0 {
		return out, nil
	}
	out.More, ins = len(ins) > contracts.MaxRunNowIncomes, ins[:min(len(ins), contracts.MaxRunNowIncomes)]
	rules, err := s.rules.LockActiveRules(ctx, userID)
	if err != nil {
		return out, err
	}
	if len(rules) == 0 {
		return out, contracts.ErrNoActiveRules
	}
	salary, err := s.ledger.Account(ctx, ins[0].SalaryLedgerAccountID)
	if err != nil {
		return out, fmt.Errorf("salary ledger account: %w", err)
	}
	for _, in := range ins {
		available := min(in.Income.Amount, max(salary.Balance, 0))
		plan, err := s.allocate(in.Income.Amount, available, allocationRules(rules))
		if err != nil {
			return out, err
		}
		if len(plan.Allocations) != len(rules) {
			return out, fmt.Errorf("allocator planned %d rules of %d", len(plan.Allocations), len(rules))
		}
		p := contracts.UnsplitIncomePreview{Income: in.Income, Available: available, Allocated: plan.Allocated,
			Remaining: in.Income.Amount - plan.Allocated, Lines: make([]contracts.RulePreviewLine, len(rules))}
		for i, a := range plan.Allocations {
			p.Lines[i] = contracts.RulePreviewLine{Rule: rules[i], Requested: a.Requested, Available: a.Available,
				Amount: a.Amount, Outcome: a.Outcome}
		}
		out.Incomes = append(out.Incomes, p)
	}
	return out, nil
}

// RunNow splits one unsplit income, or all of them oldest first up to
// MaxRunNowIncomes, by the user's active rules. Each income gets its own
// manual run; with all, the runs commit together or not at all.
func (s *Service) RunNow(ctx context.Context, userID uuid.UUID, req contracts.RunNowRequest) (contracts.RunNowResponse, error) {
	switch {
	case req.IncomeID != nil && req.All:
		return contracts.RunNowResponse{}, validator.NewValidatorError(map[string]string{
			"income_id": "Send income_id or all, not both"})
	case req.IncomeID == nil && !req.All:
		return contracts.RunNowResponse{}, validator.NewValidatorError(map[string]string{
			"income_id": "Send the income_id of an unsplit salary payment, or all: true"})
	}
	out := contracts.RunNowResponse{Runs: []contracts.SplitRunResponse{}}
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.lockUser(ctx, userID); err != nil {
			return err
		}
		ids := []uuid.UUID{}
		if req.IncomeID != nil {
			ids = append(ids, *req.IncomeID)
		} else {
			ins, err := s.incomes.UnsplitIncomes(ctx, userID, contracts.MaxRunNowIncomes)
			if err != nil {
				return err
			}
			if len(ins) == 0 {
				return contracts.ErrNothingToSplit
			}
			for _, in := range ins {
				ids = append(ids, in.Income.ID)
			}
		}
		for _, id := range ids {
			r, err := s.Run(ctx, userID, id, TriggerManual)
			if err != nil {
				return err
			}
			out.Runs = append(out.Runs, runResponse(r))
		}
		left, err := s.incomes.UnsplitIncomes(ctx, userID, 1)
		out.More = len(left) > 0
		return err
	})
	if err != nil {
		return contracts.RunNowResponse{}, err
	}
	return out, nil
}

func runResponse(r Run) contracts.SplitRunResponse {
	out := contracts.SplitRunResponse{ID: r.ID, IncomeID: r.IncomeID, Trigger: string(r.Trigger), Status: string(r.Status),
		Base: r.Base, Available: r.Available, ToWallets: r.ToWallets, ToBeneficiaries: r.ToBeneficiaries,
		Remainder: r.Remainder, CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(),
		Items: make([]contracts.SplitItemResponse, len(r.Items))}
	for i, it := range r.Items {
		item := contracts.SplitItemResponse{ID: it.ID, Position: it.Position, RuleID: it.RuleID, RuleName: it.RuleName,
			DestinationType: it.DestinationType, DestinationID: it.DestinationID, DestinationName: it.DestinationName,
			Method: it.Method, Requested: it.Requested, Available: it.Available, Actual: it.Actual,
			Status: string(it.Status), FailureReason: it.FailureReason}
		if it.SkipReason != nil {
			item.SkipReason = new(string(*it.SkipReason))
		}
		switch it.Status {
		case ItemSuccessful:
			out.Counts.Successful++
		case ItemPending:
			out.Counts.Pending++
		case ItemFailed:
			out.Counts.Failed++
		case ItemSkipped:
			out.Counts.Skipped++
		}
		out.Items[i] = item
	}
	return out
}
