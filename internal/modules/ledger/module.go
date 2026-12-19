// Package ledger keeps the double-entry record of every money movement.
// Modules that move money post journals through contracts.Ledger.
package ledger

import (
	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

type Deps struct {
	DB    database.Querier
	UoW   contracts.UnitOfWork
	Clock contracts.Clock
	IDs   contracts.IDGenerator
}

type Module struct {
	service *Service
	db      database.Querier
}

func New(d Deps) *Module {
	return &Module{service: &Service{store: &store{db: d.DB}, uow: d.UoW, clock: d.Clock, newID: d.IDs}, db: d.DB}
}

// ClosureCheck blocks an account from closing while it holds money.
func (m *Module) ClosureCheck() contracts.ClosureCheck { return closureCheck{db: m.db} }

func (m *Module) Ledger() contracts.Ledger { return m.service }

// IntegrityCheck finds unbalanced journals and drifted balances for the
// reconciliation job.
func (m *Module) IntegrityCheck() contracts.ReconciliationCheck { return integrity{db: m.db} }
