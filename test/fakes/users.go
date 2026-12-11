package fakes

import (
	"context"
	"sync"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

var _ contracts.UserDirectory = (*Users)(nil)

// Users is a UserDirectory backed by a map.
type Users struct {
	mu     sync.Mutex
	emails map[uuid.UUID]string
}

func (u *Users) Add(id uuid.UUID, email string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.emails == nil {
		u.emails = map[uuid.UUID]string{}
	}
	u.emails[id] = email
}

func (u *Users) ContactEmail(_ context.Context, id uuid.UUID) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	email, ok := u.emails[id]
	if !ok {
		return "", contracts.ErrNotFound
	}
	return email, nil
}
