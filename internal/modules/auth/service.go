package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

const (
	maxNameChars  = 100
	maxEmailBytes = 254
)

// takenEmailMessage goes to the owner of an email someone tried to sign up with.
const takenEmailMessage = "Someone tried to create a PaySplit account with your email address. " +
	"If it was you, sign in instead. If not, you can ignore this email: your account is unchanged."

// PasswordHasher is satisfied by crypto.PasswordHasher.
type PasswordHasher interface {
	Hash(password string) (string, error)
	Verify(hash, password string) (bool, error)
	// VerifyUnknownUser spends the time of a failed Verify.
	VerifyUnknownUser(password string)
}

var _ contracts.AuthService = (*AuthService)(nil)

type AuthService struct {
	store    contracts.AuthStore
	uow      contracts.UnitOfWork
	hasher   PasswordHasher
	notifier contracts.Notifier
	auditor  contracts.Auditor
	clock    contracts.Clock
	newID    contracts.IDGenerator
	newCode  func() (string, error)
	newToken func() (string, error)
	// onboardingChecks report the steps other modules own.
	onboardingChecks []contracts.OnboardingCheck
	// closureChecks and closureListeners belong to the modules that hold
	// money or work for users.
	closureChecks    []contracts.ClosureCheck
	closureListeners []contracts.ClosureListener
	reopenListeners  []contracts.ReopenListener
}

// SignUp creates the account and emails a verification code. For a taken email
// it creates nothing and tells the owner instead. Both paths hash the
// password, so they take about as long.
func (s *AuthService) SignUp(ctx context.Context, in contracts.SignUpInput) error {
	in.FirstName = strings.TrimSpace(in.FirstName)
	in.LastName = strings.TrimSpace(in.LastName)
	in.Email = strings.ToLower(strings.TrimSpace(in.Email))
	if err := validateSignUp(in); err != nil {
		return err
	}

	hash, err := s.hasher.Hash(in.Password)
	if err != nil {
		return fmt.Errorf("sign up: %w", err)
	}
	id, err := s.newID()
	if err != nil {
		return fmt.Errorf("sign up: generate user id: %w", err)
	}
	now := s.clock.Now()
	user := &contracts.User{
		ID: id, FirstName: in.FirstName, LastName: in.LastName, Email: in.Email,
		PasswordHash: hash, CreatedAt: now, UpdatedAt: now, Role: contracts.RoleUser,
	}

	return s.uow.Do(ctx, func(ctx context.Context) error {
		err := s.store.CreateUser(ctx, user)
		if errors.Is(err, contracts.ErrUserAlreadyExists) {
			return s.emailTaken(ctx, user.Email, now.UTC().Format("2006-01-02"))
		}
		if err != nil {
			return fmt.Errorf("sign up: %w", err)
		}
		if err := s.auditor.Record(ctx, contracts.AuditEvent{
			ActorType: contracts.ActorUser, ActorID: id, Action: "auth.user_registered",
			EntityType: "user", EntityID: id,
		}); err != nil {
			return fmt.Errorf("sign up: %w", err)
		}
		if _, err := s.issueCode(ctx, id, contracts.TokenEmailVerification, now); err != nil {
			return fmt.Errorf("sign up: %w", err)
		}
		return nil
	})
}

// emailTaken alerts the owner at most once a day, so repeated attempts
// can't flood their inbox.
func (s *AuthService) emailTaken(ctx context.Context, email, day string) error {
	owner, err := s.store.GetUserByEmail(ctx, email)
	if errors.Is(err, contracts.ErrUserNotFound) {
		// Not wrapped: a not-found error would answer 404 and give the email away.
		return errors.New("sign up: the account holding a taken email was not found")
	}
	if err != nil {
		return fmt.Errorf("sign up: find email owner: %w", err)
	}
	if err := s.auditor.Record(ctx, contracts.AuditEvent{
		ActorType: contracts.ActorAnonymous, Action: "auth.signup_email_taken",
		EntityType: "user", EntityID: owner.ID,
	}); err != nil {
		return fmt.Errorf("sign up: %w", err)
	}
	if err := s.notifier.Notify(ctx, contracts.Notification{
		UserID: owner.ID, Type: contracts.NotifySecurityAlert, EventKey: "signup_attempt:" + day,
		Data: map[string]string{"message": takenEmailMessage},
	}); err != nil {
		return fmt.Errorf("sign up: %w", err)
	}
	return nil
}

func validateSignUp(in contracts.SignUpInput) error {
	v := validator.NewValidator()
	checkName(v, "first_name", "First name", in.FirstName)
	checkName(v, "last_name", "Last name", in.LastName)

	v.Check(in.Email != "", "email", "Email is required")
	if in.Email != "" {
		v.Check(len(in.Email) <= maxEmailBytes && validator.Matches(in.Email, validator.EmailRX),
			"email", "Email address is not valid")
	}

	if p := passwordProblem(in.Password, in.Email); p != "" {
		v.AddError("password", p)
	}
	v.Check(in.ConfirmPassword != "", "confirm_password", "Confirm your password")
	if in.ConfirmPassword != "" {
		v.Check(in.ConfirmPassword == in.Password, "confirm_password", "Passwords do not match")
	}

	if !v.Valid() {
		return validator.NewValidatorError(v.Errors)
	}
	return nil
}

func checkName(v *validator.Validator, field, label, name string) {
	switch {
	case name == "":
		v.AddError(field, label+" is required")
	case !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl):
		v.AddError(field, label+" contains characters that aren't allowed")
	case utf8.RuneCountInString(name) > maxNameChars:
		v.AddError(field, fmt.Sprintf("%s must be at most %d characters", label, maxNameChars))
	}
}

// Login starts a session. Five wrong passwords in a row lock the account
// for lockoutDuration; while locked even the right password gets
// ErrInvalidCredentials, so a lock doesn't reveal that the email exists. The
// owner is alerted when the lock starts.
func (s *AuthService) Login(ctx context.Context, email, password string) (*contracts.LoginResult, error) {
	return s.login(ctx, email, password, contracts.RoleUser)
}

// AdminLogin is Login for admin accounts.
func (s *AuthService) AdminLogin(ctx context.Context, email, password string) (*contracts.LoginResult, error) {
	return s.login(ctx, email, password, contracts.RoleAdmin)
}

// login signs in an account with the role. The right password for an
// account with another role is ErrInvalidCredentials, as a wrong one is,
// so neither login reveals the other's accounts.
func (s *AuthService) login(ctx context.Context, email, password string, role contracts.Role) (*contracts.LoginResult, error) {
	email = strings.ToLower(strings.TrimSpace(email))

	v := validator.NewValidator()
	v.Check(email != "", "email", "Email is required")
	v.Check(password != "", "password", "Password is required")
	if !v.Valid() {
		return nil, validator.NewValidatorError(v.Errors)
	}

	user, err := s.store.GetUserByEmail(ctx, email)
	if errors.Is(err, contracts.ErrUserNotFound) {
		// Same error and same bcrypt work as a wrong password.
		s.hasher.VerifyUnknownUser(password)
		return nil, contracts.ErrInvalidCredentials
	}
	if err != nil {
		return nil, fmt.Errorf("login: %w", err)
	}
	// Hash before the lock check, so a locked account answers as slowly.
	ok, err := s.hasher.Verify(user.PasswordHash, password)
	if err != nil {
		return nil, fmt.Errorf("login: %w", err)
	}

	var (
		pair   contracts.TokenPair
		result error
	)
	err = s.uow.Do(ctx, func(ctx context.Context) error {
		result = nil
		if err := s.store.LockUser(ctx, user.ID); err != nil {
			return err
		}
		failures, lockedUntil, err := s.store.LoginFailures(ctx, user.ID)
		if err != nil {
			return err
		}
		now := s.clock.Now()
		switch {
		case lockedUntil != nil && now.Before(*lockedUntil):
			result = contracts.ErrInvalidCredentials
			return nil
		case !ok:
			result = contracts.ErrInvalidCredentials
			return s.loginFailed(ctx, user.ID, failures+1, now)
		case user.Role != role:
			result = contracts.ErrInvalidCredentials
			return nil
		case user.ClosedAt != nil:
			// Only the right password learns the account is closed.
			result = contracts.ErrAccountClosed
			return nil
		}
		if failures > 0 || lockedUntil != nil {
			if err := s.store.SetLoginFailures(ctx, user.ID, 0, nil); err != nil {
				return err
			}
		}
		if user.EmailVerifiedAt == nil {
			result = contracts.ErrEmailNotVerified
			return nil
		}
		pair, err = s.startSession(ctx, user, now)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("login: %w", err)
	}
	if result != nil {
		return nil, result
	}
	return &contracts.LoginResult{User: user, Tokens: pair}, nil
}

// loginFailed counts a wrong password at login.
func (s *AuthService) loginFailed(ctx context.Context, userID uuid.UUID, failures int, now time.Time) error {
	return s.passwordFailed(ctx, userID, failures, now, contracts.AuditEvent{
		ActorType: contracts.ActorAnonymous, Action: "auth.login_failed", EntityType: "user", EntityID: userID,
	})
}

// passwordFailed records a wrong password as failed and counts it, locking
// the account at maxLoginFailures.
func (s *AuthService) passwordFailed(ctx context.Context, userID uuid.UUID, failures int, now time.Time, failed contracts.AuditEvent) error {
	if err := s.auditor.Record(ctx, failed); err != nil {
		return err
	}
	if failures < maxLoginFailures {
		return s.store.SetLoginFailures(ctx, userID, failures, nil)
	}
	until := lockoutEnds(now)
	if err := s.store.SetLoginFailures(ctx, userID, 0, &until); err != nil {
		return err
	}
	if err := s.auditor.Record(ctx, contracts.AuditEvent{
		ActorType: contracts.ActorAnonymous, Action: "auth.account_locked", EntityType: "user", EntityID: userID,
	}); err != nil {
		return err
	}
	return s.notifier.Notify(ctx, contracts.Notification{
		UserID: userID, Type: contracts.NotifySecurityAlert, EventKey: "locked:" + until.UTC().Format(time.RFC3339Nano),
		Data: map[string]string{"message": lockedMessage},
	})
}

// actorOf is the audit actor type for a user with the role.
func actorOf(role contracts.Role) contracts.ActorType {
	if role == contracts.RoleAdmin {
		return contracts.ActorAdmin
	}
	return contracts.ActorUser
}
