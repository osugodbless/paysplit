package auth

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
	"golang.org/x/crypto/bcrypt"
)

const (
	// dummyHash is a bcrypt hash of a random password used for timing attack mitigation.
	dummyHash = "$2a$10$WkcuMITsGEtdm/ScvldHzekBfu9qXc0ANJZa3lcF7qvER0Nag2s1S"
)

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
}

func NewAuthService(store contracts.AuthStore) *AuthService {
	return &AuthService{
		store: store,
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
	if err != nil {
		// Mitigate timing attacks
		_ = bcrypt.CompareHashAndPassword([]byte(dummyHash), []byte(password))

		return nil, fmt.Errorf("auth service: login: %w", err)
	}

	err = bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password))
	if err != nil {
		return nil, fmt.Errorf("auth service: login: %w", contracts.ErrInvalidCredentials)
	}

	return user, nil
}
