package contracts

import (
	"context"

	"github.com/google/uuid"
)

// ActorType says who performed an audited action.
type ActorType string

// Actor types. A system action (a job, a webhook) has no actor id.
const (
	ActorUser   ActorType = "user"
	ActorAdmin  ActorType = "admin"
	ActorSystem ActorType = "system"
)

// AuditEvent is one sensitive action to record: who did what to which
// entity. The auditor adds the id, time, request id, client IP and user
// agent itself.
type AuditEvent struct {
	ActorType ActorType
	// ActorID is the user or admin id; uuid.Nil exactly when ActorType is
	// ActorSystem, or when nobody is signed in yet (a failed sign-in).
	ActorID uuid.UUID
	// Action names what happened, as "<module>.<verb_or_event>" in lowercase
	// snake case: "auth.login_failed", "wallet.created".
	Action string
	// EntityType and EntityID name what the action touched ("wallet" and its
	// id). Both are empty when the action touches no single entity.
	EntityType string
	EntityID   uuid.UUID
	// Metadata holds a few short details. Values under keys that look secret
	// (password, token, bvn, nin, ...) are redacted and account numbers are
	// masked before storing, but never put personal data here on purpose:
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
