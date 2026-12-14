package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Onboarding step names, in the order a user completes them.
const (
	StepEmail         = "email"
	StepProfile       = "profile"
	StepKYC           = "kyc"
	StepSalaryAccount = "salary_account"
)

// OnboardingCheck reports whether one onboarding step is done. Modules that
// own a step (KYC, salary account) provide one.
type OnboardingCheck interface {
	Step() string
	StepDone(ctx context.Context, userID uuid.UUID) (bool, error)
}

type Profile struct {
	User       User
	Onboarding OnboardingProgress
	// NextSalaryDate is nil until a salary day is set.
	NextSalaryDate *time.Time
}

type OnboardingProgress struct {
	Steps []OnboardingStep `json:"steps"`
	// NextStep is the first step not done, or "" when all are.
	NextStep string `json:"next_step" example:"profile"`
	Complete bool   `json:"complete" example:"false"`
}

type OnboardingStep struct {
	Name string `json:"name" example:"profile" enums:"email,profile,kyc,salary_account"`
	Done bool   `json:"done" example:"false"`
}

// UpdateProfileInput changes only the fields that are not nil.
type UpdateProfileInput struct {
	FirstName *string
	LastName  *string
	Country   *string
	Phone     *string
	SalaryDay *int
	// CurrentPassword confirms a change to an existing phone or country.
	CurrentPassword string
}

// ProfileUpdate is the complete new state the store writes.
type ProfileUpdate struct {
	FirstName string
	LastName  string
	Country   string
	Phone     string
	SalaryDay int
	At        time.Time
}

type UpdateProfileRequest struct {
	FirstName *string `json:"first_name,omitempty" example:"Ada" maxLength:"100"`
	LastName  *string `json:"last_name,omitempty" example:"Lovelace" maxLength:"100"`
	// ISO 3166-1 alpha-2. Only NG is supported for now.
	Country *string `json:"country,omitempty" example:"NG" enums:"NG"`
	// A Nigerian mobile number: 08031234567, +2348031234567 or 2348031234567.
	// Spaces, dashes and brackets are ignored.
	Phone *string `json:"phone,omitempty" example:"0803 123 4567"`
	// Day of the month salary is expected, 1 to 31. A day a month doesn't
	// have falls on its last day. An estimate only: it triggers nothing.
	SalaryDay *int `json:"salary_day,omitempty" example:"25" minimum:"1" maximum:"31"`
	// Required to change a phone or country that is already set; not needed
	// to set them the first time or to change anything else.
	CurrentPassword string `json:"current_password,omitempty" example:"correct-horse-battery"`
}

type ProfileResponse struct {
	ID            uuid.UUID `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e6f"`
	FirstName     string    `json:"first_name" example:"Ada"`
	LastName      string    `json:"last_name" example:"Lovelace"`
	Email         string    `json:"email" example:"ada@example.com"`
	EmailVerified bool      `json:"email_verified" example:"true"`
	Role          Role      `json:"role" example:"user" swaggertype:"string" enums:"user,admin"`
	// Empty until the profile is set up.
	Country string `json:"country" example:"NG"`
	// Masked: the country code and the last four digits only.
	Phone string `json:"phone" example:"+234******4567"`
	// Null until set.
	SalaryDay *int `json:"salary_day" example:"25"`
	// The next expected salary date in Lagos time (YYYY-MM-DD), today
	// included; null until salary_day is set. An estimate, not a payment.
	NextSalaryDate *string            `json:"next_salary_date" example:"2026-12-25"`
	CreatedAt      time.Time          `json:"created_at" example:"2026-12-12T09:00:00Z"`
	Onboarding     OnboardingProgress `json:"onboarding"`
}
