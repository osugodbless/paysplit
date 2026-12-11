package contracts

import (
	"context"
	"regexp"

	"github.com/google/uuid"
)

// ActorType says who performed an audited action.
type ActorType string

// User and admin actors need an ActorID; system and anonymous ones have none.
const (
	ActorUser   ActorType = "user"
	ActorAdmin  ActorType = "admin"
	ActorSystem ActorType = "system"
	// ActorAnonymous is someone not signed in, e.g. a failed sign-in.
	ActorAnonymous ActorType = "anonymous"
)

// AuditEvent is one sensitive action. The auditor adds the id, time,
// request id, client IP and user agent.
type AuditEvent struct {
	ActorType ActorType
	ActorID   uuid.UUID
	// Action is "<module>.<event>" in snake case, e.g. "wallet.created".
	Action string
	// EntityType and EntityID are both set or both empty.
	EntityType string
	EntityID   uuid.UUID
	// Metadata keys are snake case. Secret-looking values and long numbers
	// are redacted as a safety net; never put secrets or personal data here.
	Metadata map[string]string
}

// Auditor records sensitive actions in the append-only audit log. Record
// joins the unit of work in ctx, so the action and its row commit together.
type Auditor interface {
	Record(ctx context.Context, event AuditEvent) error
}

const (
	MaxAuditActionLen      = 100
	MaxAuditEntityTypeLen  = 50
	MaxAuditMetadataKeys   = 20
	MaxAuditMetadataKeyLen = 64
	// Longer metadata values are cut, not rejected.
	MaxAuditMetadataValueLen = 512
)

var (
	auditActionRX = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	auditWordRX   = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

var (
	errAuditActorType     = NewError(ErrInvalidInput, "audit_actor_type", "unknown audit actor type")
	errAuditActorIDNeeded = NewError(ErrInvalidInput, "audit_actor_id_needed", "a user or admin actor needs an actor id")
	errAuditActorIDSet    = NewError(ErrInvalidInput, "audit_actor_id_set", "a system or anonymous actor has no actor id")
	errAuditAction        = NewError(ErrInvalidInput, "audit_action", `action must look like "module.event" in lowercase snake case, at most 100 bytes`)
	errAuditEntityPair    = NewError(ErrInvalidInput, "audit_entity_pair", "entity type and entity id go together: set both or neither")
	errAuditEntityType    = NewError(ErrInvalidInput, "audit_entity_type", "entity type must be lowercase snake case, at most 50 bytes")
	errAuditMetadataCount = NewError(ErrInvalidInput, "audit_metadata_count", "at most 20 metadata entries")
	errAuditMetadataKey   = NewError(ErrInvalidInput, "audit_metadata_key", "metadata keys must be lowercase snake case, at most 64 bytes")
)

// Validate returns ErrInvalidInput if e breaks a rule. Every Auditor,
// fakes included, calls it.
func (e AuditEvent) Validate() error {
	switch e.ActorType {
	case ActorUser, ActorAdmin:
		if e.ActorID == uuid.Nil {
			return errAuditActorIDNeeded
		}
	case ActorSystem, ActorAnonymous:
		if e.ActorID != uuid.Nil {
			return errAuditActorIDSet
		}
	default:
		return errAuditActorType
	}
	if len(e.Action) > MaxAuditActionLen || !auditActionRX.MatchString(e.Action) {
		return errAuditAction
	}
	if (e.EntityType == "") != (e.EntityID == uuid.Nil) {
		return errAuditEntityPair
	}
	if e.EntityType != "" && (len(e.EntityType) > MaxAuditEntityTypeLen || !auditWordRX.MatchString(e.EntityType)) {
		return errAuditEntityType
	}
	if len(e.Metadata) > MaxAuditMetadataKeys {
		return errAuditMetadataCount
	}
	for k := range e.Metadata {
		if len(k) > MaxAuditMetadataKeyLen || !auditWordRX.MatchString(k) {
			return errAuditMetadataKey
		}
	}
	return nil
}
