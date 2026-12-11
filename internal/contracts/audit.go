package contracts

import (
	"context"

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
	// snake case keys. Before storing, a key with a secret word (password,
	// token, key, bvn, nin, otp, pin, ...) has its value redacted, a key with
	// an account word (account, acct, nuban) is masked to the last four
	// characters, and a bare 10 or 11 digit value is masked under any key
	// but an amount key. Still, never put personal data here on purpose:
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
