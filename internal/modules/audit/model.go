package audit

import (
	"net/netip"
	"time"

	"github.com/google/uuid"
)

// row is one audit.audit_logs row as the store writes and reads it.
type row struct {
	ID         uuid.UUID
	OccurredAt time.Time
	ActorType  string
	ActorID    *uuid.UUID
	Action     string
	EntityType *string
	EntityID   *uuid.UUID
	RequestID  *string
	IP         *netip.Addr
	UserAgent  *string
	Metadata   map[string]string
}
