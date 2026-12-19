// Package reconciliation runs the consistency checks other modules provide
// on a schedule and on demand, keeps what they found, and shows it to
// admins. Each disagreement is one finding, open until a run no longer
// finds it; both changes are audited.
package reconciliation

import (
	"log/slog"
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Deps struct {
	DB        database.Querier
	UoW       contracts.UnitOfWork
	Checks    []contracts.ReconciliationCheck
	Auditor   contracts.Auditor
	Clock     contracts.Clock
	IDs       contracts.IDGenerator
	Log       *slog.Logger
	Verifier  contracts.SessionVerifier
	Responder *httpx.Responder
}

type Module struct {
	service *Service
	handler *Handler
}

func New(d Deps) *Module {
	s := &Service{store: &store{db: d.DB}, uow: d.UoW, checks: d.Checks, auditor: d.Auditor, clock: d.Clock, ids: d.IDs, log: d.Log}
	return &Module{service: s, handler: &Handler{service: s, verifier: d.Verifier, res: d.Responder}}
}

func (m *Module) RegisterRoutes(mux httpx.Routes) {
	admin := func(f http.HandlerFunc) http.Handler {
		return httpx.RequireAuth(m.handler.verifier, m.handler.res)(
			httpx.RequireRole(contracts.RoleAdmin, contracts.ErrAdminRequired, m.handler.res)(f))
	}
	mux.Handle("GET /v1/admin/reconciliation", admin(m.handler.handleGet))
	mux.Handle("POST /v1/admin/reconciliation/run", admin(m.handler.handleRun))
}

// Worker runs the checks once a day.
func (m *Module) Worker() *Worker { return &Worker{s: m.service, log: m.service.log, every: tick} }
