package auth

import (
	"context"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

// errWrongPassword is the answer to a sensitive change made with the wrong
// current password.
func errWrongPassword() error {
	return validator.NewValidatorError(map[string]string{"current_password": "Current password is incorrect"})
}

// reauth applies a check of the signed-in user's password, inside a unit of
// work with the user locked; the caller runs the bcrypt check first and
// passes its result. As at login, a wrong password counts toward the
// sign-in lockout, and while the account is locked no password is accepted.
// denied is the error to report after the unit of work commits, so that a
// counted failure is kept while the change is not made.
func (s *AuthService) reauth(ctx context.Context, user *contracts.User, ok bool) (denied, err error) {
	failures, lockedUntil, err := s.store.LoginFailures(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	now := s.clock.Now()
	switch {
	case lockedUntil != nil && now.Before(*lockedUntil):
		return contracts.ErrPasswordAttemptsLocked, nil
	case !ok:
		return errWrongPassword(), s.passwordFailed(ctx, user.ID, failures+1, now, contracts.AuditEvent{
			ActorType: actorOf(user.Role), ActorID: user.ID, Action: "auth.reauth_failed", EntityType: "user", EntityID: user.ID,
		})
	}
	if failures > 0 || lockedUntil != nil {
		return nil, s.store.SetLoginFailures(ctx, user.ID, 0, nil)
	}
	return nil, nil
}

// lockoutEnds is when a lockout starting at now ends.
func lockoutEnds(now time.Time) time.Time { return now.Add(lockoutDuration) }
