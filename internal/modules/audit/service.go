package audit

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

var _ contracts.Auditor = (*Service)(nil)

// Service records audit events. It implements contracts.Auditor.
type Service struct {
	store *store
	clock contracts.Clock
	newID contracts.IDGenerator
}

// Record validates event, fills in the id, time and request details from
// ctx, redacts the metadata and writes the row.
func (s *Service) Record(ctx context.Context, event contracts.AuditEvent) error {
	if err := event.Validate(); err != nil {
		return fmt.Errorf("audit: invalid event %q: %w", event.Action, err)
	}
	id, err := s.newID()
	if err != nil {
		return fmt.Errorf("audit: generate id: %w", err)
	}

	r := row{
		ID:         id,
		OccurredAt: s.clock.Now().UTC(),
		ActorType:  string(event.ActorType),
		ActorID:    optionalID(event.ActorID),
		Action:     event.Action,
		EntityID:   optionalID(event.EntityID),
		Metadata:   redact(event.Metadata),
	}
	if event.EntityType != "" {
		r.EntityType = &event.EntityType
	}
	if rid := httpx.RequestIDFrom(ctx); rid != "" {
		r.RequestID = &rid
	}
	if c, ok := httpx.ClientFrom(ctx); ok {
		if c.IP.IsValid() {
			r.IP = &c.IP
		}
		if c.UserAgent != "" {
			r.UserAgent = &c.UserAgent
		}
	}

	if err := s.store.insert(ctx, r); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	return nil
}

func optionalID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}
