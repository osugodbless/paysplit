// Package reporting keeps the transaction history: one row per money
// movement, written by the module that owns it, read by the user.
package reporting

import (
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Deps struct {
	DB        database.Querier
	Ledger    contracts.Ledger
	UoW       contracts.UnitOfWork
	Clock     contracts.Clock
	IDs       contracts.IDGenerator
	Sessions  contracts.SessionVerifier
	Responder *httpx.Responder
}

type Module struct {
	service *Service
	handler *Handler
}

func New(d Deps) *Module {
	s := &Service{store: &store{db: d.DB}, ledger: d.Ledger, uow: d.UoW, clock: d.Clock, ids: d.IDs}
	return &Module{service: s, handler: &Handler{service: s, sessions: d.Sessions, res: d.Responder}}
}

func (m *Module) RegisterRoutes(mux httpx.Routes) {
	authed := httpx.RequireAuth(m.handler.sessions, m.handler.res)
	mux.Handle("GET /v1/dashboard", authed(http.HandlerFunc(m.handler.handleDashboard)))
	mux.Handle("GET /v1/statements", authed(http.HandlerFunc(m.handler.handleStatement)))
	mux.Handle("GET /v1/transactions", authed(http.HandlerFunc(m.handler.handleList)))
	mux.Handle("GET /v1/transactions/{id}", authed(http.HandlerFunc(m.handler.handleGet)))
	mux.Handle("GET /v1/transactions/{id}/receipt", authed(http.HandlerFunc(m.handler.handleReceipt)))
}

// Recorder writes the history for the modules that move money.
func (m *Module) Recorder() contracts.TransactionRecorder { return m.service }

// SetSources gives the dashboard the modules it reads. Call it while
// wiring, before serving.
func (m *Module) SetSources(s Sources) { m.service.sources = s }
