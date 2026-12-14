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
	// VerifyEmail returns ErrInvalidVerificationCode for an unknown email and
	// for a wrong, expired, used or burned code alike.
	VerifyEmail(ctx context.Context, in VerifyEmailInput) error
	// ResendVerification returns nil whether or not the email belongs to an
	// unverified account.
	ResendVerification(ctx context.Context, email string) error
	// Login starts a session. It returns ErrEmailNotVerified only after the
	// password checks out.
	Login(ctx context.Context, email, password string) (*LoginResult, error)
	// Refresh swaps a refresh token for a new pair. A refresh token used a
	// second time revokes its whole family.
	Refresh(ctx context.Context, refreshToken string) (TokenPair, error)
	// Logout ends the caller's login: its session and every refresh of it.
	Logout(ctx context.Context, p Principal) error
	// LogoutAll ends every session the caller's user has.
	LogoutAll(ctx context.Context, p Principal) error
	// ForgotPassword emails a reset code. It returns nil whether or not the
	// email is registered.
	ForgotPassword(ctx context.Context, email string) error
	// ResetPassword sets a new password with a reset code and ends every
	// session. It returns ErrInvalidResetCode for an unknown email too.
	ResetPassword(ctx context.Context, in ResetPasswordInput) error
	// ChangePassword checks the current password, sets the new one and ends
	// the user's other logins.
	ChangePassword(ctx context.Context, p Principal, in ChangePasswordInput) error
	// Profile returns the caller's profile and onboarding progress.
	Profile(ctx context.Context, p Principal) (*Profile, error)
	// UpdateProfile changes the fields that are set and returns the result.
	UpdateProfile(ctx context.Context, p Principal, in UpdateProfileInput) (*Profile, error)
	// ClosureStatus lists what keeps the caller's account from closing.
	ClosureStatus(ctx context.Context, p Principal) (ClosureStatusResponse, error)
	// CloseAccount closes the caller's account once nothing is left in it.
	CloseAccount(ctx context.Context, p Principal, in CloseAccountInput) error
}

type AuthStore interface {
	// CreateUser returns ErrUserAlreadyExists for a taken email without
	// failing the transaction it runs in.
	CreateUser(ctx context.Context, user *User) error
	GetUserByEmail(ctx context.Context, email string) (*User, error)
	GetUserByID(ctx context.Context, id uuid.UUID) (*User, error)
	// LockUser locks the user's row until the transaction ends, so changes
	// to one user's tokens run one at a time.
	LockUser(ctx context.Context, id uuid.UUID) error
	// MarkEmailVerified keeps the first verification time if one is set.
	MarkEmailVerified(ctx context.Context, userID uuid.UUID, at time.Time) error

	// InsertToken returns ErrLiveTokenExists, without failing the
	// transaction, when the user already has a live token for the purpose.
	InsertToken(ctx context.Context, t *Token) error
	// ConsumeLiveTokens consumes the user's live tokens for the purpose.
	ConsumeLiveTokens(ctx context.Context, userID uuid.UUID, purpose TokenPurpose, at time.Time) error
	// LockLiveToken returns the user's live token for the purpose, locked
	// until the transaction ends, or ErrTokenNotFound.
	LockLiveToken(ctx context.Context, userID uuid.UUID, purpose TokenPurpose) (*Token, error)
	CreateSession(ctx context.Context, s *Session) error
	// SessionOwner returns the user a refresh token hash belongs to, live or
	// not, without locking, or ErrSessionNotFound.
	SessionOwner(ctx context.Context, refreshHash []byte) (uuid.UUID, error)
	// LockSessionByRefresh returns the session the refresh token hash
	// belongs to, live or not, locked until the transaction ends, or
	// ErrSessionNotFound.
	LockSessionByRefresh(ctx context.Context, refreshHash []byte) (*Session, error)
	MarkSessionRotated(ctx context.Context, id uuid.UUID, at time.Time) error
	// ReplacementRotated reports whether any session that replaced the
	// given one has been rotated in turn.
	ReplacementRotated(ctx context.Context, id uuid.UUID) (bool, error)
	RevokeFamily(ctx context.Context, familyID uuid.UUID, at time.Time) error
	RevokeUserSessions(ctx context.Context, userID uuid.UUID, at time.Time) error
	// PrincipalByAccess returns the caller for a live, unexpired access
	// token hash, with the user's current role, or ErrSessionNotFound.
	PrincipalByAccess(ctx context.Context, accessHash []byte, now time.Time) (Principal, error)

	// UpdateProfile writes the user's names, country and phone.
	UpdateProfile(ctx context.Context, userID uuid.UUID, u ProfileUpdate) error
	// CloseUser marks the user closed at the time given.
	CloseUser(ctx context.Context, userID uuid.UUID, at time.Time) error
	// ReopenUser clears a closed user's closure.
	ReopenUser(ctx context.Context, userID uuid.UUID, at time.Time) error
	// SetPassword stores a new password hash and clears any login lockout.
	SetPassword(ctx context.Context, userID uuid.UUID, hash string, at time.Time) error
	// LoginFailures returns the consecutive failed logins and the lockout end.
	LoginFailures(ctx context.Context, userID uuid.UUID) (int, *time.Time, error)
	SetLoginFailures(ctx context.Context, userID uuid.UUID, failures int, lockedUntil *time.Time) error
	// RevokeOtherSessions ends the user's sessions outside keepFamily.
	RevokeOtherSessions(ctx context.Context, userID, keepFamily uuid.UUID, at time.Time) error
	// SessionHistory reports whether the user has any session created at or
	// after since, and whether one of them came from userAgent.
	SessionHistory(ctx context.Context, userID uuid.UUID, userAgent string, since time.Time) (any, known bool, err error)

	// UpdateToken saves the attempt count and consumed time.
	UpdateToken(ctx context.Context, t *Token) error
	// RecentTokens counts the user's tokens for the purpose created at or
	// after since, live or not, and returns the newest one's creation time.
	RecentTokens(ctx context.Context, userID uuid.UUID, purpose TokenPurpose, since time.Time) (int, time.Time, error)
}

type TokenPurpose string

const (
	TokenEmailVerification TokenPurpose = "email_verification" //nolint:gosec // a purpose name, not a credential
	TokenPasswordReset     TokenPurpose = "password_reset"     //nolint:gosec // a purpose name, not a credential
)

// Token is a one-time code sent by email. Live means not consumed; a live
// token can still be expired.
type Token struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	Purpose    TokenPurpose
	CodeHash   []byte
	Attempts   int
	ExpiresAt  time.Time
	CreatedAt  time.Time
	ConsumedAt *time.Time
}

type VerifyEmailInput struct {
	Email string
	Code  string
}

type ResetPasswordInput struct {
	Email           string
	Code            string
	Password        string
	ConfirmPassword string
}

type ChangePasswordInput struct {
	CurrentPassword string
	NewPassword     string
	ConfirmPassword string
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

type VerifyEmailRequest struct {
	Email string `json:"email" example:"ada@example.com"`
	// Code is the six digits from the verification email.
	Code string `json:"code" example:"042917"`
}

type ResendVerificationRequest struct {
	Email string `json:"email" example:"ada@example.com"`
}

type ForgotPasswordRequest struct {
	Email string `json:"email" example:"ada@example.com"`
}

type ResetPasswordRequest struct {
	Email string `json:"email" example:"ada@example.com"`
	// Code is the six digits from the reset email.
	Code            string `json:"code" example:"042917"`
	Password        string `json:"password" example:"new-horse-battery-staple"`
	ConfirmPassword string `json:"confirm_password" example:"new-horse-battery-staple"`
}

type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password" example:"correct-horse-battery"`
	NewPassword     string `json:"new_password" example:"new-horse-battery-staple"`
	ConfirmPassword string `json:"confirm_password" example:"new-horse-battery-staple"`
}

type MessageResponse struct {
	Message string `json:"message" example:"Email verified."`
}

type LoginRequest struct {
	Email    string `json:"email" example:"ada@example.com"`
	Password string `json:"password" example:"correct-horse-battery"`
}

type UserResponse struct {
	ID        string    `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e6f"`
	FirstName string    `json:"first_name" example:"Ada"`
	LastName  string    `json:"last_name" example:"Lovelace"`
	Email     string    `json:"email" example:"ada@example.com"`
	Role      Role      `json:"role" example:"user" enums:"user,admin" swaggertype:"string"`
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
	Role            Role
	// Country (ISO 3166-1 alpha-2) and Phone (E.164) are empty until the
	// profile is set up, and set together.
	Country string
	Phone   string
	// SalaryDay is the day of the month salary is expected, 1 to 31, or 0
	// when not set.
	SalaryDay int
	// ClosedAt is set once the account is closed; it can't sign in then.
	ClosedAt *time.Time
}
