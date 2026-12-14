package auth

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

const accountClosedMessage = "Your PaySplit account was closed. Your transaction history is kept. If you didn't close it, contact support."

// errBlocked rolls the closure back when a check finds something left.
var errBlocked = errors.New("account has blockers")

// ClosureStatus lists what keeps the caller's account from closing.
func (s *AuthService) ClosureStatus(ctx context.Context, p contracts.Principal) (contracts.ClosureStatusResponse, error) {
	if p.Role != contracts.RoleUser {
		return contracts.ClosureStatusResponse{}, contracts.ErrForbidden
	}
	blockers, err := s.closureBlockers(ctx, p.UserID)
	if err != nil {
		return contracts.ClosureStatusResponse{}, fmt.Errorf("closure status: %w", err)
	}
	return contracts.ClosureStatusResponse{CanClose: len(blockers) == 0, Blockers: blockers}, nil
}

// CloseAccount closes the caller's account once nothing is left in it. It
// needs the current password, which counts toward the sign-in lockout as
// at login. Closing ends every session, keeps every record, and lets the
// other modules close what they hold for the user in the same unit of work;
// their checks run after, so nothing can arrive in between.
func (s *AuthService) CloseAccount(ctx context.Context, p contracts.Principal, in contracts.CloseAccountInput) error {
	if p.Role != contracts.RoleUser {
		return contracts.ErrForbidden
	}
	if in.CurrentPassword == "" {
		return validator.NewValidatorError(map[string]string{"current_password": "Enter your password to close your account"})
	}
	user, err := s.store.GetUserByID(ctx, p.UserID)
	if errors.Is(err, contracts.ErrUserNotFound) {
		return contracts.ErrInvalidSession
	}
	if err != nil {
		return fmt.Errorf("close account: %w", err)
	}
	ok, err := s.hasher.Verify(user.PasswordHash, in.CurrentPassword)
	if err != nil {
		return fmt.Errorf("close account: %w", err)
	}
	var denied error
	err = s.uow.Do(ctx, func(ctx context.Context) error {
		denied = nil
		if err := s.store.LockUser(ctx, user.ID); err != nil {
			return err
		}
		cur, err := s.store.GetUserByID(ctx, user.ID)
		if err != nil {
			return err
		}
		if cur.ClosedAt != nil {
			denied = contracts.ErrAccountClosed
			return nil
		}
		if denied, err = s.reauth(ctx, cur, ok); err != nil || denied != nil {
			return err
		}
		c := contracts.AccountClosure{UserID: user.ID, ActorType: contracts.ActorUser, ActorID: user.ID, At: s.clock.Now()}
		return s.closeUser(ctx, c, true)
	})
	if errors.Is(err, errBlocked) {
		return contracts.ErrAccountNotEmpty
	}
	if err != nil {
		return fmt.Errorf("close account: %w", err)
	}
	return denied
}

// closeUser closes what the other modules hold for the user, then, if
// checked, returns errBlocked when anything is left: the listeners hold
// their locks by then, so nothing new can arrive. It then closes the
// account, ends its sessions and codes, and tells the owner.
func (s *AuthService) closeUser(ctx context.Context, c contracts.AccountClosure, checked bool) error {
	for _, l := range s.closureListeners {
		if err := l.OnAccountClosed(ctx, c); err != nil {
			return err
		}
	}
	if checked {
		blockers, err := s.closureBlockers(ctx, c.UserID)
		if err != nil {
			return err
		}
		if len(blockers) > 0 {
			return errBlocked
		}
	}
	if err := s.store.CloseUser(ctx, c.UserID, c.At); err != nil {
		return err
	}
	if err := s.store.RevokeUserSessions(ctx, c.UserID, c.At); err != nil {
		return err
	}
	for _, purpose := range []contracts.TokenPurpose{contracts.TokenEmailVerification, contracts.TokenPasswordReset} {
		if err := s.store.ConsumeLiveTokens(ctx, c.UserID, purpose, c.At); err != nil {
			return err
		}
	}
	event := contracts.AuditEvent{ActorType: c.ActorType, ActorID: c.ActorID,
		Action: "auth.account_closed", EntityType: "user", EntityID: c.UserID}
	message := accountClosedMessage
	if c.ActorType == contracts.ActorAdmin {
		event.Metadata = map[string]string{"reason": c.Reason, "checked": strconv.FormatBool(checked)}
		message = accountForceClosedNote
	}
	if err := s.auditor.Record(ctx, event); err != nil {
		return err
	}
	return s.notifier.Notify(ctx, contracts.Notification{
		UserID: c.UserID, Type: contracts.NotifySecurityAlert, EventKey: "account_closed:" + c.At.UTC().Format(time.RFC3339Nano),
		Data: map[string]string{"message": message},
	})
}

// closureBlockers asks every check, in the order they were added.
func (s *AuthService) closureBlockers(ctx context.Context, userID uuid.UUID) ([]contracts.ClosureBlocker, error) {
	blockers := []contracts.ClosureBlocker{}
	for _, c := range s.closureChecks {
		found, err := c.ClosureBlockers(ctx, userID)
		if err != nil {
			return nil, err
		}
		blockers = append(blockers, found...)
	}
	return blockers, nil
}

// AddClosureCheck lets a module that holds money or work for users block
// a closure. Call it while wiring, before serving.
func (s *AuthService) AddClosureCheck(c contracts.ClosureCheck) {
	s.closureChecks = append(s.closureChecks, c)
}

// AddClosureListener lets a module close what it holds for a user when the
// account closes. Call it while wiring, before serving.
func (s *AuthService) AddClosureListener(l contracts.ClosureListener) {
	s.closureListeners = append(s.closureListeners, l)
}
