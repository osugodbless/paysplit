package fakes

import (
	"context"
	"maps"
	"sync"

	"github.com/osugodbless/paysplit/internal/contracts"
)

var _ contracts.Auditor = (*Auditor)(nil)

// Auditor records events in memory. Like the real one, it validates them.
type Auditor struct {
	mu     sync.Mutex
	events []contracts.AuditEvent
	// Err, if set, fails Record.
	Err error
}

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

// Events returns copies, oldest first.
func (a *Auditor) Events() []contracts.AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]contracts.AuditEvent, len(a.events))
	for i, e := range a.events {
		out[i] = copyEvent(e)
	}
	return out
}

func copyEvent(e contracts.AuditEvent) contracts.AuditEvent {
	e.Metadata = maps.Clone(e.Metadata)
	return e
}
