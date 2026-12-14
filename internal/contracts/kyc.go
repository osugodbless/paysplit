package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// KYCStatus is a user's verification status.
type KYCStatus string

const (
	KYCNotStarted             KYCStatus = "not_started"
	KYCInProgress             KYCStatus = "in_progress"
	KYCPendingReview          KYCStatus = "pending_review"
	KYCActionRequired         KYCStatus = "action_required"
	KYCApproved               KYCStatus = "approved"
	KYCRejected               KYCStatus = "rejected"
	KYCReverificationRequired KYCStatus = "reverification_required"
)

// KYC identity methods.
const (
	KYCMethodBVN = "bvn"
	KYCMethodNIN = "nin"
)

// Eligibility decides which financial actions a user may take. Every
// restricted action calls RequireFinancial on the server.
type Eligibility interface {
	Eligibility(ctx context.Context, userID uuid.UUID) (EligibilityStatus, error)
	// RequireFinancial returns ErrKYCRequired unless the user is approved.
	RequireFinancial(ctx context.Context, userID uuid.UUID) error
}

// KYCDirectory gives admin views verification for many users at once.
type KYCDirectory interface {
	// Eligibilities returns a status for every id; a user who never started
	// is not_started.
	Eligibilities(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]EligibilityStatus, error)
	// CountApproved counts the users who passed verification.
	CountApproved(ctx context.Context) (int, error)
}

// KYC records verification progress for the modules that run the checks.
type KYC interface {
	Eligibility
	// Begin starts verification with a BVN or NIN, keeping only its last
	// four digits.
	Begin(ctx context.Context, userID uuid.UUID, method, identifier string) error
	// ApplyProviderResult moves the user's status by a provider result,
	// through the provider mapping table.
	ApplyProviderResult(ctx context.Context, userID uuid.UUID, r ProviderResult) error
}

// ProviderResult is one outcome from the verification provider, e.g.
// Provider "dojah", Check "lookup", Outcome "success".
type ProviderResult struct {
	Provider  string
	Check     string
	Outcome   string
	Reference string
	// Reason is shown to the user when action is required.
	Reason string
}

type EligibilityStatus struct {
	Status KYCStatus `json:"status" example:"approved"`
	Tier   int       `json:"tier" example:"1"`
	// Whether the user may run splits, receive salary and send transfers.
	CanUseFinancialActions bool `json:"can_use_financial_actions" example:"true"`
	// Kobo: 100000000 is ₦1,000,000.00.
	PerTransactionLimit int64 `json:"per_transaction_limit" example:"100000000"`
	// Kobo: 500000000 is ₦5,000,000.00.
	DailyLimit int64 `json:"daily_limit" example:"500000000"`
}

type KYCNextStep struct {
	Code    string `json:"code" example:"complete_liveness"`
	Message string `json:"message" example:"Take a selfie to finish verifying your identity"`
}

type KYCStatusResponse struct {
	Status KYCStatus `json:"status" example:"in_progress"`
	// bvn or nin, null before verification starts.
	Method *string `json:"method" example:"bvn"`
	// Only the last four digits, e.g. *******1234.
	Identifier       *string           `json:"identifier" example:"*******1234"`
	IdentityVerified bool              `json:"identity_verified" example:"true"`
	LivenessVerified bool              `json:"liveness_verified" example:"false"`
	Reason           string            `json:"reason" example:""`
	NextStep         *KYCNextStep      `json:"next_step"`
	Eligibility      EligibilityStatus `json:"eligibility"`
	UpdatedAt        *time.Time        `json:"updated_at" example:"2026-12-12T09:00:00Z"`
}

// KYCIdentityRequest submits a BVN or NIN. The names checked against it are
// the ones on the user's profile.
type KYCIdentityRequest struct {
	// bvn or nin.
	Method string `json:"method" example:"bvn" enums:"bvn,nin"`
	// 11 digits. Only the last four are kept.
	Number string `json:"number" example:"22222222222"`
}

// ProfileSource gives the KYC module the user's names and country.
type ProfileSource interface {
	Profile(ctx context.Context, p Principal) (*Profile, error)
}

var (
	ErrIdentityInUse = NewError(ErrConflict, "identity_in_use",
		"this BVN or NIN is already verified on another account")
	ErrKYCAttemptsExceeded = NewError(ErrBusinessRule, "kyc_attempts_exceeded",
		"too many identity checks; try again in 24 hours")
	ErrProfileIncomplete = NewError(ErrBusinessRule, "profile_incomplete",
		"set your country and phone number on your profile first")
	ErrKYCRequired = NewError(ErrForbidden, "kyc_required",
		"verify your identity before doing this; see GET /v1/kyc/status for the next step")
	ErrKYCTransitionNotAllowed = NewError(ErrConflict, "kyc_transition_not_allowed",
		"your verification can't move to that status from where it is")
)
