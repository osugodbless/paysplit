package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type (
	RuleDestinationType string
	RuleMethod          string
	RuleStatus          string
)

const (
	RuleToWallet      RuleDestinationType = "wallet"
	RuleToBeneficiary RuleDestinationType = "beneficiary"

	RuleFixed      RuleMethod = "fixed"
	RulePercentage RuleMethod = "percentage"

	RuleDraft  RuleStatus = "draft"
	RuleActive RuleStatus = "active"
	RulePaused RuleStatus = "paused"
)

type CreateRuleRequest struct {
	Name            string              `json:"name" example:"Rent" maxLength:"100"`
	DestinationType RuleDestinationType `json:"destination_type" example:"wallet" enums:"wallet,beneficiary"`
	DestinationID   uuid.UUID           `json:"destination_id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e70"`
	Method          RuleMethod          `json:"method" example:"percentage" enums:"fixed,percentage"`
	// Fixed rules only. Kobo: 5000000 is ₦50,000.00.
	Amount *int64 `json:"amount,omitempty" example:"5000000" minimum:"1"`
	// Percentage rules only, in basis points of the original salary:
	// 2500 is 25%, 10000 is 100%.
	BasisPoints *int `json:"basis_points,omitempty" example:"2500" minimum:"1" maximum:"10000"`
	// 1 runs first, 10 last; equal priorities run oldest rule first.
	Priority int `json:"priority" example:"1" minimum:"1" maximum:"10"`
}

type RuleDestination struct {
	Type RuleDestinationType `json:"type" example:"wallet" enums:"wallet,beneficiary"`
	ID   uuid.UUID           `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e70"`
	// Null once the wallet or beneficiary is deleted.
	Name *string `json:"name" example:"Rent" extensions:"x-nullable"`
}

type RuleResponse struct {
	ID          uuid.UUID       `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e80"`
	Name        string          `json:"name" example:"Rent"`
	Destination RuleDestination `json:"destination"`
	Method      RuleMethod      `json:"method" example:"percentage" enums:"fixed,percentage"`
	// Kobo; null for percentage rules.
	Amount *int64 `json:"amount" example:"5000000" extensions:"x-nullable"`
	// Basis points (2500 is 25%); null for fixed rules.
	BasisPoints *int       `json:"basis_points" example:"2500" extensions:"x-nullable"`
	Priority    int        `json:"priority" example:"1"`
	Status      RuleStatus `json:"status" example:"draft" enums:"draft,active,paused"`
	CreatedAt   time.Time  `json:"created_at" example:"2026-12-12T09:00:00Z"`
	UpdatedAt   time.Time  `json:"updated_at" example:"2026-12-12T09:00:00Z"`
}

// RuleDestinationCheck answers whether a rule can be made for a
// destination, so a form opened from a wallet or beneficiary can start
// with it chosen.
type RuleDestinationCheck struct {
	Destination RuleDestination `json:"destination"`
	// The destination's rule, to change instead of making another; null
	// when there is none.
	Rule *RuleRef `json:"rule" extensions:"x-nullable"`
	// True when a new rule can be made for it.
	CanCreate bool `json:"can_create" example:"true"`
}

var (
	ErrRuleNotFound = NewError(ErrNotFound, "rule_not_found", "split rule not found")
	ErrRuleExists   = NewError(ErrConflict, "rule_exists",
		"this destination already has a split rule; change that rule instead")
	ErrRulePercentOver = NewError(ErrBusinessRule, "rule_percentages_over_100",
		"your percentage rules would add up to more than 100%")
	ErrTooManyRules = NewError(ErrBusinessRule, "too_many_rules", "you have reached the limit of 50 split rules")
)

type RuleListResponse struct {
	// In execution order: priority, then oldest first.
	Rules []RuleResponse `json:"rules"`
}

// RuleReader lets other modules read a user's rules.
type RuleReader interface {
	// ActiveRules returns the user's active rules in execution order.
	ActiveRules(ctx context.Context, userID uuid.UUID) ([]RuleResponse, error)
}
