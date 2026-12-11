package fakes

import (
	"context"
	"sync"

	"github.com/osugodbless/paysplit/internal/contracts"
)

var _ contracts.Auditor = (*Auditor)(nil)

// Auditor is a contracts.Auditor that keeps events in memory, so a module's
// tests can assert what it audited. Like the real one, it rejects an event
// that fails contracts.AuditEvent.Validate. Set Err to make Record fail.
type Auditor struct {
	mu     sync.Mutex
	events []contracts.AuditEvent
	// Err, if set, is returned by Record, and the event is not kept.
	Err error
}

// Record keeps a copy of event. It returns the event's validation error, or
// Err, without keeping it.
func (a *Auditor) Record(_ context.Context, event contracts.AuditEvent) error {
	if err := event.Validate(); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.Err != nil {
		return a.Err
	}
	if event.Metadata != nil {
		md := make(map[string]string, len(event.Metadata))
		for k, v := range event.Metadata {
			md[k] = v
		}
		event.Metadata = md
	}
	a.events = append(a.events, event)
	return nil
}

// Events returns a copy of the recorded events, oldest first.
func (a *Auditor) Events() []contracts.AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]contracts.AuditEvent(nil), a.events...)
}
