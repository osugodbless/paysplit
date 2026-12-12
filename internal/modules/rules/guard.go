package rules

import (
	"context"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

var (
	_ contracts.WalletGuard      = (*Service)(nil)
	_ contracts.BeneficiaryGuard = (*Service)(nil)
)

// CheckWalletDelete blocks deleting a wallet an active rule pays into. It
// runs in the wallet's delete transaction and takes the same lock as
// activation, so a rule can't be activated onto a wallet being deleted.
func (s *Service) CheckWalletDelete(ctx context.Context, userID, walletID uuid.UUID) error {
	return s.checkDelete(ctx, userID, contracts.RuleToWallet, walletID, contracts.ErrWalletInUse)
}

// CheckBeneficiaryDelete blocks deleting a beneficiary an active rule pays.
func (s *Service) CheckBeneficiaryDelete(ctx context.Context, userID, beneficiaryID uuid.UUID) error {
	return s.checkDelete(ctx, userID, contracts.RuleToBeneficiary, beneficiaryID, contracts.ErrBeneficiaryInUse)
}

func (s *Service) checkDelete(ctx context.Context, userID uuid.UUID, t contracts.RuleDestinationType, id uuid.UUID, inUse error) error {
	if err := s.store.lockUser(ctx, userID); err != nil {
		return err
	}
	r, err := s.store.byDestination(ctx, userID, t, id)
	if err != nil {
		return err
	}
	if r != nil && r.Status == contracts.RuleActive {
		return inUse
	}
	return nil
}
