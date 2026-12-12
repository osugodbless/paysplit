package kyc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/crypto"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

// A user gets maxAttempts identity checks the provider answers per
// attemptWindow.
const (
	maxAttempts   = 5
	attemptWindow = 24 * time.Hour
	// recordTimeout bounds the writes after the provider has answered.
	recordTimeout = 5 * time.Second
)

// Attempt outcomes.
const (
	outcomePending     = "pending"
	outcomeMatched     = "matched"
	outcomeMismatch    = "mismatch"
	outcomeNotFound    = "not_found"
	outcomeUnavailable = "unavailable"
)

const (
	reasonMismatch = "The name on your profile doesn't match this %s. Check your first and last name, or the number, and try again."
	reasonNotFound = "We couldn't find this %s. Check the number and try again."
)

type attempt struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	Method    string
	Last4     string
	Outcome   string
	CreatedAt time.Time
}

// SubmitIdentity checks a BVN or NIN against the names on the user's
// profile with the provider for their country, and moves their status by
// the answer. Only the last four digits and a keyed hash are kept.
func (s *Service) SubmitIdentity(ctx context.Context, pr contracts.Principal, in contracts.KYCIdentityRequest) (contracts.KYCStatusResponse, error) {
	method, number := strings.ToLower(strings.TrimSpace(in.Method)), strings.TrimSpace(in.Number)
	v := validator.NewValidator()
	v.Check(method == contracts.KYCMethodBVN || method == contracts.KYCMethodNIN, "method", "must be bvn or nin")
	v.Check(identifierRE.MatchString(number), "number", "must be 11 digits")
	if !v.Valid() {
		return contracts.KYCStatusResponse{}, v
	}
	if s.identity == nil || len(s.hashKey) == 0 {
		return contracts.KYCStatusResponse{}, contracts.ErrVerificationUnavailable
	}
	prof, err := s.profiles.Profile(ctx, pr)
	if err != nil {
		return contracts.KYCStatusResponse{}, fmt.Errorf("kyc: %w", err)
	}
	if prof.User.Country == "" {
		return contracts.KYCStatusResponse{}, contracts.ErrProfileIncomplete
	}
	userID, last4 := pr.UserID, number[len(number)-4:]
	hash := crypto.SignHMACSHA512(s.hashKey, []byte(method+":"+number))

	a, err := s.reserve(ctx, userID, method, last4, hash)
	if err != nil {
		return contracts.KYCStatusResponse{}, err
	}
	match, err := s.identity.VerifyIdentity(ctx, prof.User.Country, contracts.IdentityClaim{
		Method: method, Identifier: number, FirstName: prof.User.FirstName, LastName: prof.User.LastName})
	// The provider has been asked: record the outcome even if the client
	// has gone, so the attempt isn't left pending and counted for nothing.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	var ev event
	reason := ""
	label := strings.ToUpper(method)
	switch {
	case errors.Is(err, contracts.ErrIdentityNotFound):
		ev, a.Outcome, reason = identityFailed, outcomeNotFound, fmt.Sprintf(reasonNotFound, label)
	case err != nil:
		if ferr := s.store.finishAttempt(ctx, a.ID, outcomeUnavailable); ferr != nil {
			return contracts.KYCStatusResponse{}, fmt.Errorf("kyc: %w", ferr)
		}
		if contracts.KindOf(err) != nil {
			return contracts.KYCStatusResponse{}, err
		}
		return contracts.KYCStatusResponse{}, fmt.Errorf("kyc: verify identity: %w", redacted{err, number})
	case !match.Matched():
		ev, a.Outcome, reason = identityFailed, outcomeMismatch, fmt.Sprintf(reasonMismatch, label)
	default:
		ev, a.Outcome = identityVerified, outcomeMatched
	}
	if err := s.record(ctx, a, hash, ev, reason); err != nil {
		return contracts.KYCStatusResponse{}, err
	}
	return s.Status(ctx, userID)
}

// reserve checks that the user may submit this identity now and records a
// pending attempt, under the user's lock so concurrent submissions can't
// get past the retry limit.
func (s *Service) reserve(ctx context.Context, userID uuid.UUID, method, last4 string, hash []byte) (attempt, error) {
	a := attempt{UserID: userID, Method: method, Last4: last4, Outcome: outcomePending}
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.lockUser(ctx, userID); err != nil {
			return err
		}
		p, err := s.store.get(ctx, userID)
		if err != nil {
			return err
		}
		now := s.now()
		if _, err := begin(p, method, last4, now); err != nil {
			return err
		}
		owner, taken, err := s.store.identityOwner(ctx, hash)
		if err != nil {
			return err
		}
		if taken && owner != userID {
			return contracts.ErrIdentityInUse
		}
		n, err := s.store.countAttempts(ctx, userID, now.Add(-attemptWindow))
		if err != nil {
			return err
		}
		if n >= maxAttempts {
			return contracts.ErrKYCAttemptsExceeded
		}
		if a.ID, err = s.ids(); err != nil {
			return err
		}
		a.CreatedAt = now
		return s.store.insertAttempt(ctx, a)
	})
	if err != nil {
		return attempt{}, fmt.Errorf("kyc: %w", err)
	}
	return a, nil
}

// record applies the provider's answer: it starts verification, passes or
// fails the identity check, keeps the hash of a verified identity and
// finishes the attempt, in one transaction.
func (s *Service) record(ctx context.Context, a attempt, hash []byte, ev event, reason string) error {
	approved := false
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.lockUser(ctx, a.UserID); err != nil {
			return err
		}
		p, err := s.store.get(ctx, a.UserID)
		if err != nil {
			return err
		}
		now := s.now()
		next, err := begin(p, a.Method, a.Last4, now)
		if err != nil {
			return err
		}
		next, _, err = apply(next, ev, reason, now, s.requireLiveness)
		if err != nil {
			return err
		}
		if ev == identityVerified {
			next.IdentityHash = hash
		}
		if err := s.store.save(ctx, next); err != nil {
			return err
		}
		if err := s.store.finishAttempt(ctx, a.ID, a.Outcome); err != nil {
			return err
		}
		if err := s.tell(ctx, p.Status, next); err != nil {
			return err
		}
		approved = becameApproved(p.Status, next.Status)
		return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: contracts.ActorUser, ActorID: a.UserID,
			Action: "kyc.identity_submitted", EntityType: "kyc_profile", EntityID: a.UserID,
			Metadata: map[string]string{"method": a.Method, "outcome": a.Outcome,
				"from": string(p.Status), "to": string(next.Status)}})
	})
	if err != nil {
		if errors.Is(err, contracts.ErrIdentityInUse) {
			// Another account verified the same identity first.
			if ferr := s.store.finishAttempt(ctx, a.ID, outcomeMatched); ferr != nil {
				return fmt.Errorf("kyc: %w", ferr)
			}
		}
		return fmt.Errorf("kyc: %w", err)
	}
	if approved {
		s.announce(ctx, a.UserID)
	}
	return nil
}

// redacted hides the identifier in a provider error's text, which gets
// logged, and keeps the error chain for errors.Is.
type redacted struct {
	err    error
	secret string
}

func (r redacted) Error() string {
	return strings.ReplaceAll(r.err.Error(), r.secret, strings.Repeat("*", 7)+r.secret[len(r.secret)-4:])
}

func (r redacted) Unwrap() error { return r.err }
