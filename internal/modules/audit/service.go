package audit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/internal/platform/logx"
)

// Limits on an event's metadata; the database bounds the other fields.
const (
	maxMetadataKeys     = 20
	maxMetadataKeyLen   = 64
	maxMetadataValueLen = 512
)

var (
	actionRX     = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	entityTypeRX = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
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
	if err := validate(event); err != nil {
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

// One error per validation rule, so tests can tell which rule fired.
var (
	errActorType      = errors.New("unknown actor type")
	errActorIDMissing = errors.New("a user or admin actor needs an actor id")
	errActorIDSet     = errors.New("a system or anonymous actor has no actor id")
	errAction         = errors.New(`action must look like "module.event" in lowercase snake case, at most 100 characters`)
	errEntityPair     = errors.New("entity type and entity id go together: set both or neither")
	errEntityType     = errors.New("entity type must be lowercase snake case, at most 50 characters")
	errMetadataCount  = fmt.Errorf("at most %d metadata keys", maxMetadataKeys)
	errMetadataKey    = fmt.Errorf("metadata keys must be lowercase snake case, at most %d bytes", maxMetadataKeyLen)
	errMetadataValue  = fmt.Errorf("metadata values must be at most %d bytes", maxMetadataValueLen)
)

func validate(e contracts.AuditEvent) error {
	switch e.ActorType {
	case contracts.ActorUser, contracts.ActorAdmin:
		if e.ActorID == uuid.Nil {
			return errActorIDMissing
		}
	case contracts.ActorSystem, contracts.ActorAnonymous:
		if e.ActorID != uuid.Nil {
			return errActorIDSet
		}
	default:
		return fmt.Errorf("%w %q", errActorType, e.ActorType)
	}
	if len(e.Action) > 100 || !actionRX.MatchString(e.Action) {
		return errAction
	}
	if (e.EntityType == "") != (e.EntityID == uuid.Nil) {
		return errEntityPair
	}
	if e.EntityType != "" && (len(e.EntityType) > 50 || !entityTypeRX.MatchString(e.EntityType)) {
		return errEntityType
	}
	if len(e.Metadata) > maxMetadataKeys {
		return errMetadataCount
	}
	for k, v := range e.Metadata {
		if len(k) > maxMetadataKeyLen || !entityTypeRX.MatchString(k) {
			return errMetadataKey
		}
		if len(v) > maxMetadataValueLen {
			return errMetadataValue
		}
	}
	return nil
}

// redact applies the log redaction rules to metadata: values under secret
// keys become [REDACTED] and account numbers keep their last four digits.
// It also replaces invalid UTF-8 and NUL with U+FFFD, which PostgreSQL
// rejects in jsonb: values are often user-entered text, and one bad byte
// must not stop the audited action. It never returns nil, so the column
// always holds a JSON object.
func redact(md map[string]string) map[string]string {
	out := make(map[string]string, len(md))
	for k, v := range md {
		v = strings.ReplaceAll(strings.ToValidUTF8(v, "\uFFFD"), "\x00", "\uFFFD")
		out[k] = logx.ReplaceAttr(nil, slog.String(k, v)).Value.String()
	}
	return out
}

func optionalID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}
