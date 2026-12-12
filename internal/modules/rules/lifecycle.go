package rules

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

type move struct {
	action   string
	from, to contracts.RuleStatus
	// Moves that let a rule run need the user verified and the
	// destination still there.
	needsKYC bool
}

var (
	activate = move{action: "rule.activated", from: contracts.RuleDraft, to: contracts.RuleActive, needsKYC: true}
	pause    = move{action: "rule.paused", from: contracts.RuleActive, to: contracts.RulePaused}
	resume   = move{action: "rule.resumed", from: contracts.RulePaused, to: contracts.RuleActive, needsKYC: true}
)

// Activate lets a draft rule run on future salaries. The user must have
// passed identity verification.
func (s *Service) Activate(ctx context.Context, p contracts.Principal, id uuid.UUID) (contracts.RuleResponse, error) {
	return s.move(ctx, p, id, activate)
}

// Pause stops an active rule running until it is resumed.
func (s *Service) Pause(ctx context.Context, p contracts.Principal, id uuid.UUID) (contracts.RuleResponse, error) {
	return s.move(ctx, p, id, pause)
}

// Resume lets a paused rule run again, on the same checks as activation.
func (s *Service) Resume(ctx context.Context, p contracts.Principal, id uuid.UUID) (contracts.RuleResponse, error) {
	return s.move(ctx, p, id, resume)
}

// move changes a rule's status. A rule already in the target status is
// returned unchanged.
func (s *Service) move(ctx context.Context, p contracts.Principal, id uuid.UUID, m move) (contracts.RuleResponse, error) {
	var r rule
	var destName *string
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.lockUser(ctx, p.UserID); err != nil {
			return err
		}
		old, err := s.store.get(ctx, p.UserID, id)
		if err != nil {
			return err
		}
		if old.Status == m.to {
			r = old
			return nil
		}
		if old.Status != m.from {
			return contracts.ErrRuleStatusConflict
		}
		if m.needsKYC {
			if err := s.eligibility.RequireFinancial(ctx, p.UserID); err != nil {
				return err
			}
			name, err := s.destination(ctx, p.UserID, old.DestinationType, old.DestinationID)
			if errors.Is(err, contracts.ErrWalletNotFound) || errors.Is(err, contracts.ErrBeneficiaryNotFound) {
				return contracts.ErrRuleDestinationGone
			}
			if err != nil {
				return err
			}
			destName = &name
		}
		if r, err = s.store.setStatus(ctx, p.UserID, id, m.to, s.now()); err != nil {
			return err
		}
		return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: contracts.ActorUser, ActorID: p.UserID,
			Action: m.action, EntityType: "split_rule", EntityID: id, Metadata: map[string]string{
				"from": string(old.Status), "to": string(m.to)}})
	})
	if err != nil {
		return contracts.RuleResponse{}, fmt.Errorf("%s: %w", m.action, err)
	}
	if destName == nil {
		if destName, err = s.destinationName(ctx, r); err != nil {
			return contracts.RuleResponse{}, err
		}
	}
	return response(r, destName), nil
}

// Delete removes one of the caller's rules in any status. It stops running
// at once and its wallet or beneficiary can take a new rule. The rule's
// row and audit trail are kept for the splits that ran it.
func (s *Service) Delete(ctx context.Context, p contracts.Principal, id uuid.UUID) error {
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.lockUser(ctx, p.UserID); err != nil {
			return err
		}
		old, err := s.store.get(ctx, p.UserID, id)
		if err != nil {
			return err
		}
		if err := s.store.softDelete(ctx, p.UserID, id, s.now()); err != nil {
			return err
		}
		return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: contracts.ActorUser, ActorID: p.UserID,
			Action: "rule.deleted", EntityType: "split_rule", EntityID: id, Metadata: map[string]string{
				"status": string(old.Status), "destination_type": string(old.DestinationType)}})
	})
	if err != nil {
		return fmt.Errorf("delete rule: %w", err)
	}
	return nil
}
