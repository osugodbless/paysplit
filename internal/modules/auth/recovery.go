package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

const (
	// maxLoginFailures wrong passwords in a row lock the account for
	// lockoutDuration.
	maxLoginFailures = 5
	lockoutDuration  = 15 * time.Minute
	// newDeviceWindow is how far back a login looks for the same user agent.
	newDeviceWindow = 90 * 24 * time.Hour
)

const (
	lockedMessage = "Someone entered the wrong password for your PaySplit account 5 times, so sign-in is " +
		"paused for 15 minutes. If it wasn't you, reset your password."
	passwordResetMessage = "Your PaySplit password was reset and every device was signed out. " +
		"If you didn't do this, reset your password now and contact support."
	passwordChangedMessage = "Your PaySplit password was changed and your other devices were signed out. " +
		"If you didn't do this, reset your password now and contact support."
)

func newDeviceMessage(userAgent string, at time.Time) string {
	if userAgent == "" {
		userAgent = "an unknown device"
	}
	return fmt.Sprintf("New sign-in to your PaySplit account at %s UTC from %s. If it wasn't you, reset your password.",
		at.UTC().Format("2006-01-02 15:04"), userAgent)
}

// ForgotPassword emails a reset code at most once a minute and
// maxCodesPerDay times a day. Unknown emails get the same nil.
func (s *AuthService) ForgotPassword(ctx context.Context, email string) error {
	return s.forgotPassword(ctx, email, contracts.RoleUser)
}

// AdminForgotPassword is ForgotPassword for admin accounts.
func (s *AuthService) AdminForgotPassword(ctx context.Context, email string) error {
	return s.forgotPassword(ctx, email, contracts.RoleAdmin)
}

// forgotPassword sends a code only to an account with the role; any other
// email gets the same nil.
func (s *AuthService) forgotPassword(ctx context.Context, email string, role contracts.Role) error {
	email = strings.ToLower(strings.TrimSpace(email))
	v := validator.NewValidator()
	v.Check(email != "", "email", "Email is required")
	if email != "" {
		v.Check(len(email) <= maxEmailBytes && validator.Matches(email, validator.EmailRX),
			"email", "Email address is not valid")
	}
	if !v.Valid() {
		return validator.NewValidatorError(v.Errors)
	}
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		user, err := s.store.GetUserByEmail(ctx, email)
		if errors.Is(err, contracts.ErrUserNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if user.Role != role || user.ClosedAt != nil {
			return nil
		}
		return s.sendCode(ctx, user.ID, contracts.TokenPasswordReset)
	})
	if err != nil {
		return fmt.Errorf("forgot password: %w", err)
	}
	return nil
}

// ResetPassword sets a new password with a reset code. The code proves the
// email, so an unverified email becomes verified. Every session ends and
// any lockout clears.
func (s *AuthService) ResetPassword(ctx context.Context, in contracts.ResetPasswordInput) error {
	return s.resetPassword(ctx, in, contracts.RoleUser)
}

// AdminResetPassword is ResetPassword for admin accounts.
func (s *AuthService) AdminResetPassword(ctx context.Context, in contracts.ResetPasswordInput) error {
	return s.resetPassword(ctx, in, contracts.RoleAdmin)
}

// resetPassword treats an account without the role like an unknown email.
func (s *AuthService) resetPassword(ctx context.Context, in contracts.ResetPasswordInput, role contracts.Role) error {
	email := strings.ToLower(strings.TrimSpace(in.Email))
	code := strings.TrimSpace(in.Code)
	v := validator.NewValidator()
	v.Check(email != "", "email", "Email is required")
	v.Check(isCode(code), "code", "Code must be 6 digits")
	checkNewPassword(v, "password", in.Password, in.ConfirmPassword, email)
	if !v.Valid() {
		return validator.NewValidatorError(v.Errors)
	}
	hash, err := s.hasher.Hash(in.Password)
	if err != nil {
		return fmt.Errorf("reset password: %w", err)
	}

	var result error
	err = s.uow.Do(ctx, func(ctx context.Context) error {
		result = nil
		user, err := s.store.GetUserByEmail(ctx, email)
		if errors.Is(err, contracts.ErrUserNotFound) || err == nil && (user.Role != role || user.ClosedAt != nil) {
			result = contracts.ErrInvalidResetCode
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.store.LockUser(ctx, user.ID); err != nil {
			return err
		}
		now := s.clock.Now()
		ok, err := s.useCode(ctx, user.ID, contracts.TokenPasswordReset, code, now)
		if err != nil || !ok {
			result = contracts.ErrInvalidResetCode
			return err
		}
		if err := s.store.SetPassword(ctx, user.ID, hash, now); err != nil {
			return err
		}
		if err := s.store.MarkEmailVerified(ctx, user.ID, now); err != nil {
			return err
		}
		if err := s.store.RevokeUserSessions(ctx, user.ID, now); err != nil {
			return err
		}
		if err := s.auditor.Record(ctx, contracts.AuditEvent{
			ActorType: actorOf(user.Role), ActorID: user.ID, Action: "auth.password_reset",
			EntityType: "user", EntityID: user.ID,
		}); err != nil {
			return err
		}
		return s.notifier.Notify(ctx, contracts.Notification{
			UserID: user.ID, Type: contracts.NotifySecurityAlert, EventKey: "password_reset:" + now.UTC().Format(time.RFC3339Nano),
			Data: map[string]string{"message": passwordResetMessage},
		})
	})
	if err != nil {
		return fmt.Errorf("reset password: %w", err)
	}
	return result
}

// ChangePassword sets a new password after checking the current one, and
// ends every login but the caller's.
func (s *AuthService) ChangePassword(ctx context.Context, p contracts.Principal, in contracts.ChangePasswordInput) error {
	user, err := s.store.GetUserByID(ctx, p.UserID)
	if errors.Is(err, contracts.ErrUserNotFound) {
		return contracts.ErrInvalidSession
	}
	if err != nil {
		return fmt.Errorf("change password: %w", err)
	}
	v := validator.NewValidator()
	v.Check(in.CurrentPassword != "", "current_password", "Current password is required")
	checkNewPassword(v, "new_password", in.NewPassword, in.ConfirmPassword, user.Email)
	if in.NewPassword != "" && in.NewPassword == in.CurrentPassword {
		v.AddError("new_password", "New password must differ from the current one")
	}
	if !v.Valid() {
		return validator.NewValidatorError(v.Errors)
	}
	ok, err := s.hasher.Verify(user.PasswordHash, in.CurrentPassword)
	if err != nil {
		return fmt.Errorf("change password: %w", err)
	}
	var hash string
	if ok {
		if hash, err = s.hasher.Hash(in.NewPassword); err != nil {
			return fmt.Errorf("change password: %w", err)
		}
	}
	var denied error
	err = s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.LockUser(ctx, user.ID); err != nil {
			return err
		}
		var err error
		if denied, err = s.reauth(ctx, user, ok); err != nil || denied != nil {
			return err
		}
		now := s.clock.Now()
		if err := s.store.SetPassword(ctx, user.ID, hash, now); err != nil {
			return err
		}
		if err := s.store.RevokeOtherSessions(ctx, user.ID, p.FamilyID, now); err != nil {
			return err
		}
		if err := s.auditor.Record(ctx, contracts.AuditEvent{
			ActorType: actorOf(user.Role), ActorID: user.ID, Action: "auth.password_changed",
			EntityType: "user", EntityID: user.ID,
		}); err != nil {
			return err
		}
		return s.notifier.Notify(ctx, contracts.Notification{
			UserID: user.ID, Type: contracts.NotifySecurityAlert, EventKey: "password_changed:" + now.UTC().Format(time.RFC3339Nano),
			Data: map[string]string{"message": passwordChangedMessage},
		})
	})
	if err != nil {
		return fmt.Errorf("change password: %w", err)
	}
	return denied
}

func checkNewPassword(v *validator.Validator, field, password, confirm, email string) {
	if p := passwordProblem(password, email); p != "" {
		v.AddError(field, p)
	}
	v.Check(confirm != "", "confirm_password", "Confirm your password")
	if confirm != "" {
		v.Check(confirm == password, "confirm_password", "Passwords do not match")
	}
}
