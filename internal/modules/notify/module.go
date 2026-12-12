// Package notify records in-app notifications and delivers their emails
// through an outbox.
package notify

import (
	"log/slog"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Deps struct {
	DB     database.Querier
	UoW    contracts.UnitOfWork
	Clock  contracts.Clock
	IDs    contracts.IDGenerator
	Users  contracts.UserDirectory
	Mailer contracts.Mailer
	Log    *slog.Logger
}

type Module struct {
	service *Service
	worker  *Worker
}

func New(d Deps) *Module {
	s := &store{db: d.DB}
	return &Module{
		service: &Service{store: s, uow: d.UoW, clock: d.Clock, newID: d.IDs},
		worker:  &Worker{store: s, users: d.Users, mailer: d.Mailer, clock: d.Clock, log: d.Log},
	}
}

func (m *Module) Notifier() contracts.Notifier { return m.service }

func (m *Module) Service() *Service { return m.service }

func (m *Module) Worker() *Worker { return m.worker }

// Inbox serves the caller's notifications. The verifier comes from auth,
// which is built after this module because it sends through it.
func (m *Module) Inbox(verifier contracts.SessionVerifier, res *httpx.Responder) *Handler {
	return &Handler{inbox: m.service, verifier: verifier, res: res}
}
