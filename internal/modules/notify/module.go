// Package notify records in-app notifications and delivers their emails
// through an outbox (PRODUCT.md FR-24).
package notify

import (
	"log/slog"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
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
