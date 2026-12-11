// Package audit owns the append-only audit log. Other modules record
// through contracts.Auditor.
package audit

import (
	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

type Deps struct {
	DB    database.Querier
	Clock contracts.Clock
	IDs   contracts.IDGenerator
}

// Module serves no routes yet.
type Module struct {
	service *Service
}

func New(d Deps) *Module {
	return &Module{service: &Service{store: &store{db: d.DB}, clock: d.Clock, newID: d.IDs}}
}

func (m *Module) Auditor() contracts.Auditor {
	return m.service
}
