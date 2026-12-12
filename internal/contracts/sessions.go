package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type Role string

const (
	RoleUser  Role = "user"
	RoleAdmin Role = "admin"
)

// Principal is the caller an access token belongs to.
type Principal struct {
	UserID    uuid.UUID
	SessionID uuid.UUID
	// FamilyID names the login the session came from; refreshing keeps it.
	FamilyID uuid.UUID
	Role     Role
}

// SessionVerifier checks access tokens for the auth middleware.
type SessionVerifier interface {
	// VerifyAccessToken returns ErrInvalidSession for an unknown, expired,
	// rotated or revoked token.
	VerifyAccessToken(ctx context.Context, token string) (Principal, error)
}

// TokenPair is what login and refresh hand out. The tokens are never stored.
type TokenPair struct {
	AccessToken      string
	RefreshToken     string
	AccessExpiresAt  time.Time
	RefreshExpiresAt time.Time
}

type LoginResult struct {
	User   *User
	Tokens TokenPair
}

// Session is one access and refresh token pair, stored as hashes. A rotated
// or revoked session is dead.
type Session struct {
	ID               uuid.UUID
	FamilyID         uuid.UUID
	UserID           uuid.UUID
	AccessHash       []byte
	RefreshHash      []byte
	AccessExpiresAt  time.Time
	RefreshExpiresAt time.Time
	CreatedAt        time.Time
	RotatedAt        *time.Time
	RevokedAt        *time.Time
	// ParentID is the session this one replaced; nil for a login.
	ParentID *uuid.UUID
	// UserAgent is the client's at login, carried through refreshes.
	UserAgent string
}

type RefreshRequest struct {
	RefreshToken string `json:"refresh_token" example:"q3J9yX0m6l2W4cH8bVtZ1pA5sD7fG9hJ0kL2nM4oP6r"`
}

type TokenResponse struct {
	AccessToken  string `json:"access_token" example:"Zt8bQ1wE3rT5yU7iO9pA2sD4fG6hJ8kL0zX2cV4bN6m"`
	RefreshToken string `json:"refresh_token" example:"q3J9yX0m6l2W4cH8bVtZ1pA5sD7fG9hJ0kL2nM4oP6r"`
	TokenType    string `json:"token_type" example:"Bearer"`
	// AccessExpiresAt is 15 minutes after the token was issued.
	AccessExpiresAt time.Time `json:"access_expires_at" example:"2026-12-12T09:15:00Z"`
	// RefreshExpiresAt is 30 days after login; refreshing never moves it.
	RefreshExpiresAt time.Time `json:"refresh_expires_at" example:"2027-01-11T09:00:00Z"`
}

type LoginResponse struct {
	TokenResponse
	User UserResponse `json:"user"`
}
