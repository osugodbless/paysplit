package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// AdminAuthService signs admins in and manages their own accounts. Admins
// are users with the admin role; customer and admin sign-in, refresh and
// password reset never cross over.
type AdminAuthService interface {
	AdminLogin(ctx context.Context, email, password string) (*LoginResult, error)
	AdminRefresh(ctx context.Context, refreshToken string) (TokenPair, error)
	AdminForgotPassword(ctx context.Context, email string) error
	AdminResetPassword(ctx context.Context, in ResetPasswordInput) error
	AdminProfile(ctx context.Context, p Principal) (*User, error)
	UpdateAdminProfile(ctx context.Context, p Principal, in UpdateAdminProfileInput) (*User, error)
	// CreateAdmin adds an admin with a verified email. A taken email is
	// ErrUserAlreadyExists.
	CreateAdmin(ctx context.Context, in CreateAdminInput) (*User, error)
	// AdminClosureStatus shows whether a user's account is closed and what
	// it still holds.
	AdminClosureStatus(ctx context.Context, p Principal, userID uuid.UUID) (AdminClosureResponse, error)
	// AdminCloseAccount closes a user's account whatever it holds, which
	// stays frozen until it reopens.
	AdminCloseAccount(ctx context.Context, p Principal, userID uuid.UUID, in AdminAccountActionInput) error
	// AdminReopenAccount reopens a closed account and releases what it holds.
	AdminReopenAccount(ctx context.Context, p Principal, userID uuid.UUID, in AdminAccountActionInput) error
}

type CreateAdminInput struct {
	Email     string
	FirstName string
	LastName  string
	// Phone is a Nigerian mobile number in any accepted form.
	Phone    string
	Password string
}

type UpdateAdminProfileInput struct {
	FirstName *string
	LastName  *string
	Phone     *string
	// CurrentPassword confirms a change to a phone already set.
	CurrentPassword string
}

type UpdateAdminProfileRequest struct {
	FirstName *string `json:"first_name,omitempty" example:"Grace" maxLength:"100"`
	LastName  *string `json:"last_name,omitempty" example:"Hopper" maxLength:"100"`
	// A Nigerian mobile number: 08031234567, +2348031234567 or 2348031234567.
	Phone *string `json:"phone,omitempty" example:"0803 123 4567"`
	// Required to change a phone that is already set.
	CurrentPassword string `json:"current_password,omitempty" example:"correct-horse-battery"`
}

type AdminProfileResponse struct {
	ID        string `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e6f"`
	Email     string `json:"email" example:"grace@paysplit.test"`
	FirstName string `json:"first_name" example:"Grace"`
	LastName  string `json:"last_name" example:"Hopper"`
	// Masked: only the last four digits show.
	Phone     string    `json:"phone" example:"+234******4567"`
	Role      Role      `json:"role" example:"admin" swaggertype:"string" enums:"admin"`
	CreatedAt time.Time `json:"created_at" example:"2026-12-12T09:00:00Z"`
	UpdatedAt time.Time `json:"updated_at" example:"2026-12-12T09:00:00Z"`
}

var (
	ErrAdminRequired = NewError(ErrForbidden, "admin_required", "this needs an admin account")
	// ErrCustomerRequired keeps admin sessions out of customer routes.
	ErrCustomerRequired = NewError(ErrForbidden, "customer_required", "this needs a customer account")
)
