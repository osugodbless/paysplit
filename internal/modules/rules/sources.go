package rules

import (
	"context"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

var (
	_ contracts.WalletRuleSource      = (*Service)(nil)
	_ contracts.BeneficiaryRuleSource = (*Service)(nil)
)

// RuleForWallet is the live rule paying into the user's wallet, or nil.
func (s *Service) RuleForWallet(ctx context.Context, userID, walletID uuid.UUID) (*contracts.RuleRef, error) {
	return s.ruleFor(ctx, userID, contracts.RuleToWallet, walletID)
}

// RuleForBeneficiary is the live rule paying the user's beneficiary, or nil.
func (s *Service) RuleForBeneficiary(ctx context.Context, userID, beneficiaryID uuid.UUID) (*contracts.RuleRef, error) {
	return s.ruleFor(ctx, userID, contracts.RuleToBeneficiary, beneficiaryID)
}

func (s *Service) ruleFor(ctx context.Context, userID uuid.UUID, t contracts.RuleDestinationType, id uuid.UUID) (*contracts.RuleRef, error) {
	r, err := s.store.byDestination(ctx, userID, t, id)
	if err != nil || r == nil {
		return nil, err
	}
	return ref(*r), nil
}

func ref(r rule) *contracts.RuleRef {
	return &contracts.RuleRef{ID: r.ID, Name: r.Name, Status: r.Status, Method: r.Method, Amount: r.Amount,
		BasisPoints: r.BasisPoints, Priority: r.Priority}
}
