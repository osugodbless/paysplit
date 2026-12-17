package rules

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

const (
	maxRules       = 50
	maxNameRunes   = 100
	maxBasisPoints = 10000
	// maxAmount bounds a fixed rule: ₦1,000,000,000.00.
	maxAmount = 100_000_000_000
	// maxPreview bounds a preview salary, as a fixed rule is bounded.
	maxPreview = maxAmount
)

type Service struct {
	store         *store
	uow           contracts.UnitOfWork
	wallets       contracts.Wallets
	beneficiaries contracts.Beneficiaries
	auditor       contracts.Auditor
	clock         contracts.Clock
	ids           contracts.IDGenerator
	allocate      contracts.Allocator
	eligibility   contracts.Eligibility
}

// Create saves a draft rule for one of the caller's wallets or
// beneficiaries. A draft never executes.
func (s *Service) Create(ctx context.Context, p contracts.Principal, req contracts.CreateRuleRequest) (contracts.RuleResponse, error) {
	name := strings.TrimSpace(req.Name)
	if err := validate(name, req); err != nil {
		return contracts.RuleResponse{}, err
	}
	destName, err := s.destination(ctx, p.UserID, req.DestinationType, req.DestinationID)
	if err != nil {
		return contracts.RuleResponse{}, err
	}
	id, err := s.ids()
	if err != nil {
		return contracts.RuleResponse{}, fmt.Errorf("rule id: %w", err)
	}
	now := s.now()
	r := rule{ID: id, UserID: p.UserID, Name: name, DestinationType: req.DestinationType, DestinationID: req.DestinationID,
		Method: req.Method, Amount: req.Amount, BasisPoints: req.BasisPoints, Priority: req.Priority, Status: contracts.RuleDraft,
		CreatedAt: now, UpdatedAt: now}
	err = s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.lockUser(ctx, p.UserID); err != nil {
			return err
		}
		count, bp, err := s.store.totals(ctx, p.UserID)
		if err != nil {
			return err
		}
		if count >= maxRules {
			return contracts.ErrTooManyRules
		}
		if r.BasisPoints != nil && bp+*r.BasisPoints > maxBasisPoints {
			return contracts.ErrRulePercentOver
		}
		if err := s.store.insert(ctx, r); err != nil {
			return err
		}
		return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: contracts.ActorUser, ActorID: p.UserID,
			Action: "rule.created", EntityType: "split_rule", EntityID: id, Metadata: map[string]string{
				"destination_type": string(r.DestinationType), "method": string(r.Method),
				"priority": strconv.Itoa(r.Priority)}})
	})
	if err != nil {
		return contracts.RuleResponse{}, fmt.Errorf("create rule: %w", err)
	}
	return response(r, &destName), nil
}

// Get returns one of the caller's rules.
func (s *Service) Get(ctx context.Context, p contracts.Principal, id uuid.UUID) (contracts.RuleResponse, error) {
	r, err := s.store.get(ctx, p.UserID, id)
	if err != nil {
		return contracts.RuleResponse{}, err
	}
	name, err := s.destinationName(ctx, r)
	if err != nil {
		return contracts.RuleResponse{}, err
	}
	return response(r, name), nil
}

// List returns the caller's rules in execution order, only those with
// status when it is set.
func (s *Service) List(ctx context.Context, p contracts.Principal, status contracts.RuleStatus) (contracts.RuleListResponse, error) {
	switch status {
	case "", contracts.RuleDraft, contracts.RuleActive, contracts.RulePaused:
	default:
		return contracts.RuleListResponse{}, validator.NewValidatorError(map[string]string{
			"status": "Status must be draft, active or paused, or left out for all"})
	}
	rs, err := s.store.list(ctx, p.UserID)
	if err != nil {
		return contracts.RuleListResponse{}, err
	}
	out := contracts.RuleListResponse{Rules: make([]contracts.RuleResponse, 0, len(rs))}
	for _, r := range rs {
		if status != "" && r.Status != status {
			continue
		}
		name, err := s.destinationName(ctx, r)
		if err != nil {
			return contracts.RuleListResponse{}, err
		}
		out.Rules = append(out.Rules, response(r, name))
	}
	return out, nil
}

// CheckDestination tells a form opened from a wallet or beneficiary whether
// it can make a rule for it, or which rule to change instead.
func (s *Service) CheckDestination(ctx context.Context, p contracts.Principal, t contracts.RuleDestinationType, id uuid.UUID) (contracts.RuleDestinationCheck, error) {
	if t != contracts.RuleToWallet && t != contracts.RuleToBeneficiary {
		return contracts.RuleDestinationCheck{}, validator.NewValidatorError(map[string]string{"type": "Type must be wallet or beneficiary"})
	}
	name, err := s.destination(ctx, p.UserID, t, id)
	if err != nil {
		return contracts.RuleDestinationCheck{}, err
	}
	existing, err := s.store.byDestination(ctx, p.UserID, t, id)
	if err != nil {
		return contracts.RuleDestinationCheck{}, err
	}
	out := contracts.RuleDestinationCheck{Destination: contracts.RuleDestination{Type: t, ID: id, Name: &name}, CanCreate: existing == nil}
	if existing != nil {
		out.Rule = ref(*existing)
	}
	return out, nil
}

// destination checks that the caller owns the live wallet or beneficiary
// and returns its name.
func (s *Service) destination(ctx context.Context, userID uuid.UUID, t contracts.RuleDestinationType, id uuid.UUID) (string, error) {
	switch t {
	case contracts.RuleToWallet:
		w, err := s.wallets.Get(ctx, userID, id)
		if err != nil {
			return "", err
		}
		return w.Name, nil
	default:
		b, err := s.beneficiaries.Get(ctx, userID, id)
		if err != nil {
			return "", err
		}
		return b.Name, nil
	}
}

// destinationName is the destination's name, or nil once it is deleted.
func (s *Service) destinationName(ctx context.Context, r rule) (*string, error) {
	name, err := s.destination(ctx, r.UserID, r.DestinationType, r.DestinationID)
	if errors.Is(err, contracts.ErrWalletNotFound) || errors.Is(err, contracts.ErrBeneficiaryNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &name, nil
}

func validate(name string, req contracts.CreateRuleRequest) error {
	v := validator.NewValidator()
	switch {
	case name == "":
		v.AddError("name", "Rule name is required")
	case utf8.RuneCountInString(name) > maxNameRunes || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl):
		v.AddError("name", "Rule name must be at most 100 characters, without control characters")
	}
	v.Check(req.DestinationType == contracts.RuleToWallet || req.DestinationType == contracts.RuleToBeneficiary,
		"destination_type", "Destination type must be wallet or beneficiary")
	v.Check(req.DestinationID != uuid.Nil, "destination_id", "Choose a wallet or beneficiary")
	switch req.Method {
	case contracts.RuleFixed:
		v.Check(req.Amount != nil && *req.Amount >= 1 && *req.Amount <= maxAmount, "amount",
			"Amount must be from 1 to 100000000000 kobo")
		v.Check(req.BasisPoints == nil, "basis_points", "Leave basis_points out of a fixed rule")
	case contracts.RulePercentage:
		v.Check(req.BasisPoints != nil && *req.BasisPoints >= 1 && *req.BasisPoints <= maxBasisPoints, "basis_points",
			"Basis points must be from 1 (0.01%) to 10000 (100%)")
		v.Check(req.Amount == nil, "amount", "Leave amount out of a percentage rule")
	default:
		v.AddError("method", "Method must be fixed or percentage")
	}
	v.Check(req.Priority >= 1 && req.Priority <= 10, "priority", "Priority must be from 1 (runs first) to 10")
	if !v.Valid() {
		return validator.NewValidatorError(v.Errors)
	}
	return nil
}

func response(r rule, destName *string) contracts.RuleResponse {
	return contracts.RuleResponse{ID: r.ID, Name: r.Name, Method: r.Method, Amount: r.Amount, BasisPoints: r.BasisPoints,
		Priority: r.Priority, Status: r.Status, CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(),
		Destination: contracts.RuleDestination{Type: r.DestinationType, ID: r.DestinationID, Name: destName}}
}

func (s *Service) now() time.Time { return s.clock.Now().UTC().Truncate(time.Microsecond) }

// AllRules implements contracts.RuleHistory.
func (s *Service) AllRules(ctx context.Context, userID uuid.UUID) ([]contracts.AdminRuleResponse, error) {
	rs, err := s.store.all(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]contracts.AdminRuleResponse, 0, len(rs))
	for _, r := range rs {
		name, err := s.destinationName(ctx, r.rule)
		if err != nil {
			return nil, err
		}
		a := contracts.AdminRuleResponse{RuleResponse: response(r.rule, name)}
		if r.DeletedAt != nil {
			a.DeletedAt = new(r.DeletedAt.UTC())
		}
		out = append(out, a)
	}
	return out, nil
}

// ActiveRules returns the user's active rules in execution order.
func (s *Service) ActiveRules(ctx context.Context, userID uuid.UUID) ([]contracts.RuleResponse, error) {
	rs, err := s.store.active(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]contracts.RuleResponse, 0, len(rs))
	for _, r := range rs {
		name, err := s.destinationName(ctx, r)
		if err != nil {
			return nil, err
		}
		out = append(out, response(r, name))
	}
	return out, nil
}

// LockActiveRules is ActiveRules under the user's rules lock, which holds
// until the caller's unit of work ends: no rule changes and no destination
// delete gets past its guard meanwhile.
func (s *Service) LockActiveRules(ctx context.Context, userID uuid.UUID) ([]contracts.RuleResponse, error) {
	if err := s.store.lockUser(ctx, userID); err != nil {
		return nil, err
	}
	return s.ActiveRules(ctx, userID)
}

// ChangePriority moves one of the caller's rules to a new priority. Within
// a priority the older rule still runs first, so moving a rule doesn't
// jump it ahead of older rules there.
func (s *Service) ChangePriority(ctx context.Context, p contracts.Principal, id uuid.UUID, priority int) (contracts.RuleResponse, error) {
	if priority < 1 || priority > 10 {
		return contracts.RuleResponse{}, validator.NewValidatorError(map[string]string{"priority": "Priority must be from 1 (runs first) to 10"})
	}
	var r rule
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.lockUser(ctx, p.UserID); err != nil {
			return err
		}
		old, err := s.store.get(ctx, p.UserID, id)
		if err != nil {
			return err
		}
		if old.Priority == priority {
			r = old
			return nil
		}
		if r, err = s.store.setPriority(ctx, p.UserID, id, priority, s.now()); err != nil {
			return err
		}
		return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: contracts.ActorUser, ActorID: p.UserID,
			Action: "rule.priority_changed", EntityType: "split_rule", EntityID: id, Metadata: map[string]string{
				"from": strconv.Itoa(old.Priority), "to": strconv.Itoa(priority)}})
	})
	if err != nil {
		return contracts.RuleResponse{}, fmt.Errorf("change rule priority: %w", err)
	}
	name, err := s.destinationName(ctx, r)
	if err != nil {
		return contracts.RuleResponse{}, err
	}
	return response(r, name), nil
}

// Preview shows what the caller's active rules, and drafts when asked,
// would do with a salary of the given amount, using the split engine's
// arithmetic. Nothing is saved or moved.
func (s *Service) Preview(ctx context.Context, p contracts.Principal, req contracts.RulePreviewRequest) (contracts.RulePreviewResponse, error) {
	if req.Amount < 1 || req.Amount > maxPreview {
		return contracts.RulePreviewResponse{}, validator.NewValidatorError(map[string]string{
			"amount": "Amount must be from 1 to 100000000000 kobo"})
	}
	rs, err := s.store.list(ctx, p.UserID)
	if err != nil {
		return contracts.RulePreviewResponse{}, err
	}
	picked := make([]rule, 0, len(rs))
	in := make([]contracts.AllocationRule, 0, len(rs))
	for _, r := range rs {
		if r.Status != contracts.RuleActive && (r.Status != contracts.RuleDraft || !req.IncludeDrafts) {
			continue
		}
		a := contracts.AllocationRule{RuleID: r.ID, Method: r.Method}
		if r.Amount != nil {
			a.Amount = *r.Amount
		}
		if r.BasisPoints != nil {
			a.BasisPoints = int64(*r.BasisPoints)
		}
		picked = append(picked, r)
		in = append(in, a)
	}
	plan, err := s.allocate(req.Amount, req.Amount, in)
	if err != nil {
		return contracts.RulePreviewResponse{}, fmt.Errorf("preview rules: %w", err)
	}
	if len(plan.Allocations) != len(picked) {
		return contracts.RulePreviewResponse{}, fmt.Errorf("preview rules: %d allocations for %d rules", len(plan.Allocations), len(picked))
	}
	out := contracts.RulePreviewResponse{Amount: req.Amount, Allocated: plan.Allocated, Remaining: plan.Remaining,
		Lines: make([]contracts.RulePreviewLine, 0, len(picked))}
	for i, r := range picked {
		a := plan.Allocations[i]
		if a.RuleID != r.ID {
			return contracts.RulePreviewResponse{}, fmt.Errorf("preview rules: allocation %d is for rule %s, not %s", i, a.RuleID, r.ID)
		}
		name, err := s.destinationName(ctx, r)
		if err != nil {
			return contracts.RulePreviewResponse{}, err
		}
		out.Lines = append(out.Lines, contracts.RulePreviewLine{Rule: response(r, name), Requested: a.Requested,
			Available: a.Available, Amount: a.Amount, Outcome: a.Outcome})
	}
	return out, nil
}
