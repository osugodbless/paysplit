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
	FirstName       string `json:"first_name" example:"Ada"`
	LastName        string `json:"last_name" example:"Lovelace"`
	Email           string `json:"email" example:"ada@example.com"`
	Password        string `json:"password" example:"correct-horse-battery"`
	ConfirmPassword string `json:"confirm_password" example:"correct-horse-battery"`
}

type SignupResponse struct {
	Message string `json:"message" example:"Check your email to continue."`
}

type LoginRequest struct {
	Email    string `json:"email" example:"ada@example.com"`
	Password string `json:"password" example:"correct-horse-battery"`
}

type UserResponse struct {
	ID        string    `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e6f"`
	Email     string    `json:"email" example:"ada@example.com"`
	CreatedAt time.Time `json:"created_at" example:"2026-12-11T09:00:00Z"`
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
