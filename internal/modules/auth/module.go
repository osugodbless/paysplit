// Package auth owns user accounts: signup, email verification, login and
// contact details.
package auth

import (
	"context"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Deps struct {
	Responder *httpx.Responder
	DB        database.Querier
	UoW       contracts.UnitOfWork
	Hasher    PasswordHasher
	Notifier  contracts.Notifier
	Auditor   contracts.Auditor
	Clock     contracts.Clock
	IDs       contracts.IDGenerator
}

type Module struct {
	httpHandler *Handler
}

func New(d Deps) *Module {
	s := &AuthService{
		store: &store{db: d.DB}, uow: d.UoW, hasher: d.Hasher,
		notifier: d.Notifier, auditor: d.Auditor, clock: d.Clock, newID: d.IDs, newCode: randomCode,
	}
	return &Module{httpHandler: NewHandler(s, d.Responder)}
}

func (m *Module) RegisterRoutes(mux httpx.Routes) {
	m.httpHandler.RegisterAuthRoutes(mux)
}

// NewDirectory gives other modules users' contact details. It needs only the
// database, so modules that auth depends on can use it too.
func NewDirectory(db database.Querier) contracts.UserDirectory {
	return &directory{store: &store{db: db}}
}

type directory struct{ store contracts.AuthStore }

// ContactEmail returns ErrUserNotFound, an ErrNotFound, for an unknown user.
func (d *directory) ContactEmail(ctx context.Context, userID uuid.UUID) (string, error) {
	user, err := d.store.GetUserByID(ctx, userID)
	if err != nil {
		return "", err
	}
	return user.Email, nil
}
