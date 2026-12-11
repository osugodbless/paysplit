// Package audit owns the append-only audit log (audit.audit_logs). Other
// modules record sensitive actions through contracts.Auditor; there is no
// way to change or delete a record.
package audit

import (
	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

// Deps are the audit module's dependencies.
type Deps struct {
	DB    database.Querier
	Clock contracts.Clock
	IDs   contracts.IDGenerator
}

// Module is the audit module. It serves no routes yet; the admin views read
// the log later.
type Module struct {
	service *Service
}

// New builds the module.
func New(d Deps) *Module {
	return &Module{service: &Service{store: &store{db: d.DB}, clock: d.Clock, newID: d.IDs}}
}

// Auditor returns the module's contracts.Auditor for other modules.
func (m *Module) Auditor() contracts.Auditor {
	return m.service
}
