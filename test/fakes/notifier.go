package fakes

import (
	"context"
	"maps"
	"sync"

	"github.com/osugodbless/paysplit/internal/contracts"
)

var _ contracts.Notifier = (*Notifier)(nil)

// Notifier records notifications in memory. Like the real one, a repeated
// user, type and event key is ignored.
type Notifier struct {
	mu   sync.Mutex
	sent []contracts.Notification
	// Err, if set, fails Notify.
	Err error
}

func (n *Notifier) Notify(_ context.Context, note contracts.Notification) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.Err != nil {
		return n.Err
	}
	for _, s := range n.sent {
		if s.UserID == note.UserID && s.Type == note.Type && s.EventKey == note.EventKey {
			return nil
		}
	}
	note.Data = maps.Clone(note.Data)
	n.sent = append(n.sent, note)
	return nil
}

// Sent returns copies, oldest first.
func (n *Notifier) Sent() []contracts.Notification {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]contracts.Notification, len(n.sent))
	for i, s := range n.sent {
		s.Data = maps.Clone(s.Data)
		out[i] = s
	}
	return out
}
