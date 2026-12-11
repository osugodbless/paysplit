package fakes

import (
	"context"
	"sync"

	"github.com/osugodbless/paysplit/internal/contracts"
)

var _ contracts.Mailer = (*Mailer)(nil)

// Mailer records sent emails. Fail, if set, decides each send's error;
// failed sends are not recorded.
type Mailer struct {
	mu   sync.Mutex
	sent []contracts.Email
	Fail func(contracts.Email) error
}

func (m *Mailer) Send(_ context.Context, e contracts.Email) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Fail != nil {
		if err := m.Fail(e); err != nil {
			return err
		}
	}
	m.sent = append(m.sent, e)
	return nil
}

// Sent returns the sent emails, oldest first.
func (m *Mailer) Sent() []contracts.Email {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]contracts.Email(nil), m.sent...)
}
