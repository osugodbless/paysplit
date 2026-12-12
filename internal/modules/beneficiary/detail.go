package beneficiary

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const recentTransfers = 10

// Detail is a beneficiary with its linked rule and newest transfers.
func (s *Service) Detail(ctx context.Context, p contracts.Principal, id uuid.UUID) (contracts.BeneficiaryDetailResponse, error) {
	b, err := s.Get(ctx, p.UserID, id)
	if err != nil {
		return contracts.BeneficiaryDetailResponse{}, err
	}
	out := contracts.BeneficiaryDetailResponse{BeneficiaryResponse: response(b), RecentTransfers: []contracts.BeneficiaryTransfer{}}
	if s.rules != nil {
		if out.SplitRule, err = s.rules.RuleForBeneficiary(ctx, p.UserID, id); err != nil {
			return contracts.BeneficiaryDetailResponse{}, fmt.Errorf("beneficiary split rule: %w", err)
		}
	}
	if s.transfers != nil {
		recent, err := s.transfers.RecentTransfers(ctx, p.UserID, id, recentTransfers)
		if err != nil {
			return contracts.BeneficiaryDetailResponse{}, fmt.Errorf("beneficiary transfers: %w", err)
		}
		if len(recent) > recentTransfers {
			recent = recent[:recentTransfers]
		}
		out.RecentTransfers = append(out.RecentTransfers, recent...)
	}
	return out, nil
}

// SetRuleSource registers the module that links split rules to beneficiaries.
func (s *Service) SetRuleSource(src contracts.BeneficiaryRuleSource) { s.rules = src }

// SetTransferSource registers the module that sends transfers.
func (s *Service) SetTransferSource(src contracts.BeneficiaryTransferSource) { s.transfers = src }
