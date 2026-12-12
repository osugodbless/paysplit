package kyc

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

type Service struct {
	store    *store
	uow      contracts.UnitOfWork
	auditor  contracts.Auditor
	notifier contracts.Notifier
	clock    contracts.Clock
	// requireLiveness makes approval wait for a liveness check.
	requireLiveness bool
	identity        contracts.IdentityVerifier
	profiles        contracts.ProfileSource
	hashKey         []byte
	ids             contracts.IDGenerator
	// listeners hear each approval after it commits. Set while wiring,
	// before the server starts.
	listeners []contracts.KYCApprovalListener
}

var _ contracts.KYC = (*Service)(nil)

// BVNs and NINs are both 11 digits.
var identifierRE = regexp.MustCompile(`^[0-9]{11}$`)

func tierOf(p profile) int {
	if p.Status == contracts.KYCApproved {
		return 1
	}
	return 0
}

func (s *Service) eligibility(ctx context.Context, p profile) (contracts.EligibilityStatus, error) {
	tier := tierOf(p)
	perTx, perDay, err := s.store.limits(ctx, tier)
	if err != nil {
		return contracts.EligibilityStatus{}, err
	}
	return contracts.EligibilityStatus{Status: p.Status, Tier: tier, CanUseFinancialActions: tier > 0,
		PerTransactionLimit: perTx, DailyLimit: perDay}, nil
}

func (s *Service) Eligibility(ctx context.Context, userID uuid.UUID) (contracts.EligibilityStatus, error) {
	p, err := s.store.get(ctx, userID)
	if err != nil {
		return contracts.EligibilityStatus{}, err
	}
	return s.eligibility(ctx, p)
}

func (s *Service) RequireFinancial(ctx context.Context, userID uuid.UUID) error {
	p, err := s.store.get(ctx, userID)
	if err != nil {
		return err
	}
	if p.Status != contracts.KYCApproved {
		return contracts.ErrKYCRequired
	}
	return nil
}

func (s *Service) Begin(ctx context.Context, userID uuid.UUID, method, identifier string) error {
	v := validator.NewValidator()
	v.Check(method == contracts.KYCMethodBVN || method == contracts.KYCMethodNIN, "method", "must be bvn or nin")
	v.Check(identifierRE.MatchString(identifier), "identifier", "must be 11 digits")
	if !v.Valid() {
		return v
	}
	return s.change(ctx, userID, contracts.ActorUser, func(p profile, now time.Time) (profile, bool, error) {
		next, err := begin(p, method, identifier[len(identifier)-4:], now)
		return next, err == nil, err
	}, map[string]string{"method": method})
}

func (s *Service) ApplyProviderResult(ctx context.Context, userID uuid.UUID, r contracts.ProviderResult) error {
	ev, err := mapResult(r)
	if err != nil {
		return err
	}
	return s.change(ctx, userID, contracts.ActorSystem, func(p profile, now time.Time) (profile, bool, error) {
		next, changed, err := apply(p, ev, strings.TrimSpace(r.Reason), now, s.requireLiveness)
		if changed {
			next.Provider = strings.ToLower(r.Provider)
			if r.Reference != "" {
				next.ProviderRef = r.Reference
			}
		}
		return next, changed, err
	}, map[string]string{"provider": strings.ToLower(r.Provider), "check": strings.ToLower(r.Check),
		"outcome": strings.ToLower(r.Outcome)})
}

func (s *Service) change(ctx context.Context, userID uuid.UUID, actor contracts.ActorType,
	fn func(profile, time.Time) (profile, bool, error), meta map[string]string) error {
	approved := false
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.lockUser(ctx, userID); err != nil {
			return err
		}
		p, err := s.store.get(ctx, userID)
		if err != nil {
			return err
		}
		now := s.now()
		next, changed, err := fn(p, now)
		if err != nil {
			return err
		}
		if !changed {
			return nil
		}
		if err := s.store.save(ctx, next); err != nil {
			return err
		}
		if err := s.tell(ctx, p.Status, next); err != nil {
			return err
		}
		approved = becameApproved(p.Status, next.Status)
		meta["from"], meta["to"] = string(p.Status), string(next.Status)
		return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: actor, ActorID: actorID(actor, userID),
			Action: "kyc.status_changed", EntityType: "kyc_profile", EntityID: userID, Metadata: meta})
	})
	if err != nil {
		return fmt.Errorf("kyc: %w", err)
	}
	if approved {
		s.announce(ctx, userID)
	}
	return nil
}

func becameApproved(from, to contracts.KYCStatus) bool {
	return to == contracts.KYCApproved && from != contracts.KYCApproved
}

// announce tells the listeners about an approval that has committed. They
// run on a context that outlives the request, as the approval does.
func (s *Service) announce(ctx context.Context, userID uuid.UUID) {
	ctx = context.WithoutCancel(ctx)
	for _, l := range s.listeners {
		l.OnKYCApproved(ctx, userID)
	}
}

// tell sends the verification result notice for a status change, in the
// transaction that makes the change.
func (s *Service) tell(ctx context.Context, from contracts.KYCStatus, next profile) error {
	n, ok := resultNotice(from, next)
	if !ok {
		return nil
	}
	if err := s.notifier.Notify(ctx, n); err != nil {
		return fmt.Errorf("notify verification result: %w", err)
	}
	return nil
}

func actorID(actor contracts.ActorType, userID uuid.UUID) uuid.UUID {
	if actor == contracts.ActorUser {
		return userID
	}
	return uuid.Nil
}

// Status is what the user sees: progress, the next step and eligibility.
func (s *Service) Status(ctx context.Context, userID uuid.UUID) (contracts.KYCStatusResponse, error) {
	p, err := s.store.get(ctx, userID)
	if err != nil {
		return contracts.KYCStatusResponse{}, err
	}
	el, err := s.eligibility(ctx, p)
	if err != nil {
		return contracts.KYCStatusResponse{}, err
	}
	out := contracts.KYCStatusResponse{Status: p.Status, Method: p.Method, IdentityVerified: p.IdentityAt != nil,
		LivenessVerified: p.LivenessAt != nil, Reason: p.Reason, NextStep: nextStep(p), Eligibility: el}
	if p.Last4 != nil {
		masked := strings.Repeat("*", 7) + *p.Last4
		out.Identifier = &masked
	}
	if !p.UpdatedAt.IsZero() {
		out.UpdatedAt = &p.UpdatedAt
	}
	return out, nil
}

func (s *Service) now() time.Time { return s.clock.Now().UTC().Truncate(time.Microsecond) }
