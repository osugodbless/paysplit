package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

const (
	maxReasonChars         = 500
	accountForceClosedNote = "Your PaySplit account was closed by support. Your transaction history is kept, and any money in it is held until the account is reopened. Contact support with any questions."
	accountReopenedNote    = "Your PaySplit account was reopened by support. Sign in to use it again. Your split rules stay paused until you resume them, and your salary account may need opening again."
)

// AdminClosureStatus shows whether a customer's account is closed and what
// it still holds.
func (s *AuthService) AdminClosureStatus(ctx context.Context, p contracts.Principal, userID uuid.UUID) (contracts.AdminClosureResponse, error) {
	if p.Role != contracts.RoleAdmin {
		return contracts.AdminClosureResponse{}, contracts.ErrAdminRequired
	}
	user, err := s.customer(ctx, userID)
	if err != nil {
		return contracts.AdminClosureResponse{}, fmt.Errorf("admin closure status: %w", err)
	}
	blockers, err := s.closureBlockers(ctx, userID)
	if err != nil {
		return contracts.AdminClosureResponse{}, fmt.Errorf("admin closure status: %w", err)
	}
	return contracts.AdminClosureResponse{UserID: user.ID, Closed: user.ClosedAt != nil, ClosedAt: user.ClosedAt, Blockers: blockers}, nil
}

// AdminCloseAccount closes a customer's account whatever it holds: the
// other modules close what they hold, and money stays where it is, frozen,
// until the account reopens. It needs the admin's password and a reason.
func (s *AuthService) AdminCloseAccount(ctx context.Context, p contracts.Principal, userID uuid.UUID, in contracts.AdminAccountActionInput) error {
	err := s.adminAccountAction(ctx, p, userID, in, func(ctx context.Context, target *contracts.User, c contracts.AccountClosure) error {
		if target.ClosedAt != nil {
			return contracts.ErrAccountAlreadyClosed
		}
		return s.closeUser(ctx, c, false)
	})
	if err != nil {
		return fmt.Errorf("admin close account: %w", err)
	}
	return nil
}

// AdminReopenAccount reopens a closed customer account: the user can sign
// in again and what the account holds is theirs to use. Split rules stay
// paused until the user resumes them.
func (s *AuthService) AdminReopenAccount(ctx context.Context, p contracts.Principal, userID uuid.UUID, in contracts.AdminAccountActionInput) error {
	err := s.adminAccountAction(ctx, p, userID, in, func(ctx context.Context, target *contracts.User, c contracts.AccountClosure) error {
		if target.ClosedAt == nil {
			return contracts.ErrAccountNotClosed
		}
		for _, l := range s.reopenListeners {
			if err := l.OnAccountReopened(ctx, c); err != nil {
				return err
			}
		}
		if err := s.store.ReopenUser(ctx, c.UserID, c.At); err != nil {
			return err
		}
		if err := s.auditor.Record(ctx, contracts.AuditEvent{ActorType: c.ActorType, ActorID: c.ActorID,
			Action: "auth.account_reopened", EntityType: "user", EntityID: c.UserID,
			Metadata: map[string]string{"reason": c.Reason}}); err != nil {
			return err
		}
		return s.notifier.Notify(ctx, contracts.Notification{
			UserID: c.UserID, Type: contracts.NotifySecurityAlert, EventKey: "account_reopened:" + c.At.UTC().Format(time.RFC3339Nano),
			Data: map[string]string{"message": accountReopenedNote},
		})
	})
	if err != nil {
		return fmt.Errorf("admin reopen account: %w", err)
	}
	return nil
}

// adminAccountAction checks the input and the admin's password, then runs
// act with the admin and the customer locked, in that order. A wrong
// password is counted and committed; nothing else changes.
func (s *AuthService) adminAccountAction(ctx context.Context, p contracts.Principal, userID uuid.UUID, in contracts.AdminAccountActionInput,
	act func(ctx context.Context, target *contracts.User, c contracts.AccountClosure) error) error {
	if p.Role != contracts.RoleAdmin {
		return contracts.ErrAdminRequired
	}
	reason := strings.TrimSpace(in.Reason)
	v := validator.NewValidator()
	v.Check(reason != "", "reason", "Say why, for the audit log")
	v.Check(utf8.RuneCountInString(reason) <= maxReasonChars, "reason", "Keep the reason to 500 characters or fewer")
	v.Check(in.CurrentPassword != "", "current_password", "Enter your password")
	if !v.Valid() {
		return validator.NewValidatorError(v.Errors)
	}
	admin, err := s.store.GetUserByID(ctx, p.UserID)
	if errors.Is(err, contracts.ErrUserNotFound) {
		return contracts.ErrInvalidSession
	}
	if err != nil {
		return err
	}
	if _, err := s.customer(ctx, userID); err != nil {
		return err
	}
	ok, err := s.hasher.Verify(admin.PasswordHash, in.CurrentPassword)
	if err != nil {
		return err
	}
	var denied error
	err = s.uow.Do(ctx, func(ctx context.Context) error {
		denied = nil
		if err := s.store.LockUser(ctx, admin.ID); err != nil {
			return err
		}
		if denied, err = s.reauth(ctx, admin, ok); err != nil || denied != nil {
			return err
		}
		if err := s.store.LockUser(ctx, userID); err != nil {
			return err
		}
		target, err := s.customer(ctx, userID)
		if err != nil {
			return err
		}
		return act(ctx, target, contracts.AccountClosure{UserID: userID, ActorType: contracts.ActorAdmin, ActorID: admin.ID,
			At: s.clock.Now(), Reason: reason})
	})
	if err != nil {
		return err
	}
	return denied
}

// customer returns the user if they exist and aren't an admin; anything
// else is ErrUserNotFound.
func (s *AuthService) customer(ctx context.Context, userID uuid.UUID) (*contracts.User, error) {
	user, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user.Role != contracts.RoleUser {
		return nil, contracts.ErrUserNotFound
	}
	return user, nil
}

// AddReopenListener lets a module reopen what it holds for a user when the
// account reopens. Call it while wiring, before serving.
func (s *AuthService) AddReopenListener(l contracts.ReopenListener) {
	s.reopenListeners = append(s.reopenListeners, l)
}
