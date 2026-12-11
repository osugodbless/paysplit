package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type AuthService interface {
	// SignUp returns nil for a new and an already registered email alike,
	// so callers can't learn which emails exist.
	SignUp(ctx context.Context, in SignUpInput) error
	Login(ctx context.Context, email, password string) (*User, error)
}

type AuthStore interface {
	// CreateUser returns ErrUserAlreadyExists for a taken email without
	// failing the transaction it runs in.
	CreateUser(ctx context.Context, user *User) error
	GetUserByEmail(ctx context.Context, email string) (*User, error)
	GetUserByID(ctx context.Context, id uuid.UUID) (*User, error)
}

type SignUpInput struct {
	FirstName       string
	LastName        string
	Email           string
	Password        string
	ConfirmPassword string
}

// DTOs (Data Transfer Object)
type SignupRequest struct {
	FirstName       string `json:"first_name"`
	LastName        string `json:"last_name"`
	Email           string `json:"email"`
	Password        string `json:"password"`
	ConfirmPassword string `json:"confirm_password"`
}

type SignupResponse struct {
	Message string `json:"message"`
}

type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type UserResponse struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
}

type User struct {
	ID              uuid.UUID
	FirstName       string
	LastName        string
	Email           string
	PasswordHash    string
	EmailVerifiedAt *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}
