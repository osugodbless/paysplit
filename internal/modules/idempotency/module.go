// Package idempotency lets clients retry requests that change money without
// running them twice.
package idempotency

import (
	"log/slog"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Deps struct {
	DB        database.Querier
	UoW       contracts.UnitOfWork
	Clock     contracts.Clock
	IDs       contracts.IDGenerator
	Responder *httpx.Responder
	Log       *slog.Logger
}

type Module struct {
	middleware *Middleware
	worker     *Worker
}

func New(d Deps) *Module {
	s := &store{db: d.DB}
	return &Module{
		middleware: &Middleware{store: s, uow: d.UoW, clock: d.Clock, newID: d.IDs, res: d.Responder, log: d.Log},
		worker:     &Worker{store: s, clock: d.Clock, log: d.Log},
	}
}

// Middleware is passed to modules whose routes move money.
func (m *Module) Middleware() contracts.Idempotency { return m.middleware }

func (m *Module) Worker() *Worker { return m.worker }
