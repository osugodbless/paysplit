package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
	"golang.org/x/crypto/bcrypt"
)

// dummyHash is a bcrypt hash of a random password. Login compares against it
// when the email is unknown, so an unknown email takes as long as a wrong
// password. Its cost must match the cost new hashes are made with (a test
// pins this).
const dummyHash = "$2a$10$WkcuMITsGEtdm/ScvldHzekBfu9qXc0ANJZa3lcF7qvER0Nag2s1S"

func ValidateUser(v *validator.Validator, email, password string) {
	// Email validation
	v.Check(email != "" && len(email) <= 254, "email", "Email field empty or too long")
	v.Check(validator.Matches(email, validator.EmailRX), "email", "Email address is not valid")

	// Password validation
	v.Check(password != "", "password", "Password field is empty")
	v.Check(len(password) >= 8 && len(password) <= 64, "password", "Password must be between 8 and 64 characters long")
}

type AuthService struct {
	store contracts.AuthStore
	// compare checks a password against a bcrypt hash. Tests replace it to
	// observe which hash Login compared against.
	compare func(hash, password []byte) error
}

func NewAuthService(store contracts.AuthStore) *AuthService {
	return &AuthService{
		store:   store,
		compare: bcrypt.CompareHashAndPassword,
	}
}

func (s *AuthService) SignUp(ctx context.Context, email, password string) (*contracts.User, error) {
	// Normalize signup data
	email = strings.ToLower(strings.TrimSpace(email))

	v := validator.NewValidator()
	if ValidateUser(v, email, password); !v.Valid() {
		return nil, validator.NewValidatorError(v.Errors)
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, fmt.Errorf("error hashing password: %w", err)
	}

	userID, err := uuid.NewV7()
	if err != nil {
		return nil, fmt.Errorf("sign up: generate user id: %w", err)
	}

	user := &contracts.User{
		ID:           userID,
		Email:        email,
		PasswordHash: string(hash),
	}

	err = s.store.CreateUser(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("auth service: sign up: %w", err)
	}

	return user, nil
}

func (s *AuthService) Login(ctx context.Context, email, password string) (*contracts.User, error) {
	// Normalize login data
	email = strings.ToLower(strings.TrimSpace(email))

	v := validator.NewValidator()
	if ValidateUser(v, email, password); !v.Valid() {
		return nil, validator.NewValidatorError(v.Errors)
	}

	user, err := s.store.GetUserByEmail(ctx, email)
	if errors.Is(err, contracts.ErrUserNotFound) {
		// An unknown email must look exactly like a wrong password: same
		// error, and a bcrypt compare so it takes the same time.
		_ = s.compare([]byte(dummyHash), []byte(password))
		return nil, contracts.ErrInvalidCredentials
	}
	if err != nil {
		// The lookup itself failed; that is a server error, not a bad login.
		return nil, fmt.Errorf("auth service: login: %w", err)
	}

	if err := s.compare([]byte(user.PasswordHash), []byte(password)); err != nil {
		return nil, contracts.ErrInvalidCredentials
	}

	return user, nil
}
