package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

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
		if _, err := s.issueCode(ctx, id, now); err != nil {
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

func (s *AuthService) Login(ctx context.Context, email, password string) (*contracts.LoginResult, error) {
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

	ok, err := s.hasher.Verify(user.PasswordHash, password)
	if err != nil {
		return nil, fmt.Errorf("login: %w", err)
	}
	if !ok {
		return nil, contracts.ErrInvalidCredentials
	}
	if user.EmailVerifiedAt == nil {
		return nil, contracts.ErrEmailNotVerified
	}
	pair, err := s.startSession(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("login: %w", err)
	}
	return &contracts.LoginResult{User: user, Tokens: pair}, nil
}
