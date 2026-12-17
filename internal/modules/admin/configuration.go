package admin

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// Configuration returns a customer's wallets, beneficiaries and every rule
// they have had.
func (s *Service) Configuration(ctx context.Context, id uuid.UUID) (contracts.AdminUserConfiguration, error) {
	c, err := s.customers.Customer(ctx, id)
	if err != nil {
		return contracts.AdminUserConfiguration{}, fmt.Errorf("admin configuration: %w", err)
	}
	wallets, err := s.wallets.ListWallets(ctx, id)
	if err != nil {
		return contracts.AdminUserConfiguration{}, fmt.Errorf("admin configuration: %w", err)
	}
	payees, err := s.payees.ListBeneficiaries(ctx, id)
	if err != nil {
		return contracts.AdminUserConfiguration{}, fmt.Errorf("admin configuration: %w", err)
	}
	rules, err := s.rules.AllRules(ctx, id)
	if err != nil {
		return contracts.AdminUserConfiguration{}, fmt.Errorf("admin configuration: %w", err)
	}
	out := contracts.AdminUserConfiguration{Customer: customerRef(id, c), Wallets: make([]contracts.WalletResponse, 0, len(wallets)),
		Beneficiaries: payees, Rules: rules}
	if out.Beneficiaries == nil {
		out.Beneficiaries = []contracts.BeneficiaryResponse{}
	}
	if out.Rules == nil {
		out.Rules = []contracts.AdminRuleResponse{}
	}
	for _, w := range wallets {
		out.Wallets = append(out.Wallets, contracts.WalletResponse{ID: w.ID, Name: w.Name, Category: w.Category,
			TargetAmount: w.TargetAmount, Description: w.Description, Balance: w.Balance, CreatedAt: w.CreatedAt.UTC(),
			UpdatedAt: w.UpdatedAt.UTC()})
	}
	return out, nil
}

// Splits returns a page of a customer's split runs, newest first.
func (s *Service) Splits(ctx context.Context, id uuid.UUID, before *uuid.UUID, limit int) (contracts.SplitRunListResponse, error) {
	if _, err := s.customers.Customer(ctx, id); err != nil {
		return contracts.SplitRunListResponse{}, fmt.Errorf("admin splits: %w", err)
	}
	out, err := s.runs.History(ctx, id, before, limit)
	if err != nil {
		return contracts.SplitRunListResponse{}, fmt.Errorf("admin splits: %w", err)
	}
	return out, nil
}
