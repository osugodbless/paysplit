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
	ErrTooManyRules       = NewError(ErrBusinessRule, "too_many_rules", "you have reached the limit of 50 split rules")
	ErrRuleStatusConflict = NewError(ErrConflict, "rule_status_conflict",
		"this rule can't do that from its current status: activate a draft, pause an active rule, resume a paused one")
	ErrRuleDestinationGone = NewError(ErrBusinessRule, "rule_destination_deleted",
		"this rule's wallet or beneficiary was deleted; delete the rule and make a new one")
	ErrNoActiveRules = NewError(ErrBusinessRule, "no_active_rules",
		"activate a split rule before splitting your salary")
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

// RuleLocker gives a split run the rules it executes.
type RuleLocker interface {
	// LockActiveRules returns the user's active rules in execution order.
	// Inside a unit of work it also keeps them from changing, and their
	// wallets and beneficiaries from being deleted, until the work ends.
	LockActiveRules(ctx context.Context, userID uuid.UUID) ([]RuleResponse, error)
}

type ChangeRulePriorityRequest struct {
	// 1 runs first, 10 last. Within a priority the older rule runs first.
	Priority int `json:"priority" example:"2" minimum:"1" maximum:"10"`
}

type RulePreviewRequest struct {
	// A salary to try the rules on, in kobo: 50000000 is ₦500,000.00.
	Amount int64 `json:"amount" example:"50000000" minimum:"1" maximum:"100000000000"`
	// Also try draft rules, as if they were active. Paused rules are always
	// left out.
	IncludeDrafts bool `json:"include_drafts" example:"true"`
}

type RulePreviewLine struct {
	Rule RuleResponse `json:"rule"`
	// Kobo the rule asks for: its fixed amount, or its share of the whole
	// salary rounded down to the kobo.
	Requested int64 `json:"requested" example:"12500000"`
	// Kobo left for this rule after the rules before it.
	Available int64 `json:"available" example:"50000000"`
	// Kobo it would get: all it asks for, or 0 when skipped.
	Amount  int64             `json:"amount" example:"12500000"`
	Outcome AllocationOutcome `json:"outcome" example:"allocated" enums:"allocated,skipped_insufficient_funds,skipped_zero_amount"`
}

type RulePreviewResponse struct {
	// Kobo.
	Amount int64 `json:"amount" example:"50000000"`
	// In execution order.
	Lines []RulePreviewLine `json:"lines"`
	// Kobo the rules would take in total.
	Allocated int64 `json:"allocated" example:"12500000"`
	// Kobo that would stay in the salary account.
	Remaining int64 `json:"remaining" example:"37500000"`
}

// RuleHistory gives admin views every rule a user has had.
type RuleHistory interface {
	// AllRules returns the user's rules in execution order, then the
	// deleted ones, most recently deleted first.
	AllRules(ctx context.Context, userID uuid.UUID) ([]AdminRuleResponse, error)
}

// AdminRuleResponse is a rule as the customer last left it.
type AdminRuleResponse struct {
	RuleResponse
	// When the customer deleted it; null while it exists.
	DeletedAt *time.Time `json:"deleted_at" example:"2026-12-13T10:00:00Z" extensions:"x-nullable"`
}
