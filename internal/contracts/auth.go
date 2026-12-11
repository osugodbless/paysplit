package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type AuthService interface {
	SignUp(ctx context.Context, email, password string) (*User, error)
	Login(ctx context.Context, email, password string) (*User, error)
}

type AuthStore interface {
	CreateUser(ctx context.Context, user *User) error
	GetUserByEmail(ctx context.Context, email string) (*User, error)
	GetUserByID(ctx context.Context, id uuid.UUID) (*User, error)
	UserExistsByEmail(ctx context.Context, email string) (bool, error)
	UserExistsByID(ctx context.Context, id uuid.UUID) (bool, error)
	UpdatePasswordHash(ctx context.Context, id uuid.UUID, newHash string) error
	DeleteUser(ctx context.Context, id uuid.UUID) error
}

// DTOs (Data Transfer Object)
type SignupRequest struct {
	Email    string `json:"email" example:"ada@example.com"`
	Password string `json:"password" example:"correct-horse-battery"`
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
	ID           uuid.UUID `db:"id"`
	Email        string    `db:"email"`
	PasswordHash string    `db:"password_hash"`
	CreatedAt    time.Time `db:"created_at"`
}
