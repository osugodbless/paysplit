package fakes

import (
	"context"
	"maps"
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
	a.events = append(a.events, copyEvent(event))
	return nil
}

// Events returns a copy of the recorded events, oldest first.
func (a *Auditor) Events() []contracts.AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]contracts.AuditEvent, len(a.events))
	for i, e := range a.events {
		out[i] = copyEvent(e)
	}
	return out
}

// copyEvent copies e with its own metadata map, so neither the caller nor
// the fake can change the other's copy.
func copyEvent(e contracts.AuditEvent) contracts.AuditEvent {
	e.Metadata = maps.Clone(e.Metadata)
	return e
}
