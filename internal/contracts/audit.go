package contracts

import (
	"context"
	"regexp"

	"github.com/google/uuid"
)

// ActorType says who performed an audited action.
type ActorType string

// Actor types. A user or admin always has an actor id; a system action
// (a job, a webhook) and an anonymous one never do.
const (
	ActorUser   ActorType = "user"
	ActorAdmin  ActorType = "admin"
	ActorSystem ActorType = "system"
	// ActorAnonymous is someone not signed in: a failed sign-in, a sign-up,
	// a password-reset request. Name the area in the action
	// ("admin.login_failed" against "auth.login_failed").
	ActorAnonymous ActorType = "anonymous"
)

// AuditEvent is one sensitive action to record: who did what to which
// entity. The auditor adds the id, time, request id, client IP and user
// agent itself.
type AuditEvent struct {
	ActorType ActorType
	// ActorID is the user or admin id. It is required for ActorUser and
	// ActorAdmin, and must be uuid.Nil for ActorSystem and ActorAnonymous.
	ActorID uuid.UUID
	// Action names what happened, as "<module>.<verb_or_event>" in lowercase
	// snake case: "auth.login_failed", "wallet.created".
	Action string
	// EntityType and EntityID name what the action touched ("wallet" and its
	// id). Both are empty when the action touches no single entity.
	EntityType string
	EntityID   uuid.UUID
	// Metadata holds a few short details, at most 20, under lowercase
	// snake case keys; values over 512 bytes are cut. Before storing, a key
	// that names a secret in a common spelling (password, pwd, token, key,
	// bvn, nin, otp, pin, card, auth_code, ...) has its value redacted, an
	// account-number key is masked to the last four characters, and every
	// number of 10 or more digits, even inside text, is masked unless the
	// value is a plain amount under a money key. This is a safety net, not
	// a guarantee: never put secrets or personal data here on purpose, as
	// audit rows are kept when an account is closed.
	Metadata map[string]string
}

// Auditor records sensitive actions in the append-only audit log.
//
// Record joins the unit of work in ctx, if any, so an action and its audit
// row commit or roll back together. An invalid event is a programming error
// and returns an error without writing anything.
type Auditor interface {
	Record(ctx context.Context, event AuditEvent) error
}

// Limits on an AuditEvent; the audit table bounds the other fields.
const (
	MaxAuditActionLen      = 100
	MaxAuditEntityTypeLen  = 50
	MaxAuditMetadataKeys   = 20
	MaxAuditMetadataKeyLen = 64
	// MaxAuditMetadataValueLen is where a longer value is cut, on a
	// character boundary. Values are often user-entered text, so a long one
	// is shortened rather than failing the audited action.
	MaxAuditMetadataValueLen = 512
)

var (
	auditActionRX = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	auditWordRX   = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// One error per rule, so tests can tell which rule fired. All are
// ErrInvalidInput.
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

// Validate reports whether e breaks a rule above. Every Auditor, fakes
// included, rejects an event that fails it, so a module's tests against a
// fake catch what production would reject.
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
