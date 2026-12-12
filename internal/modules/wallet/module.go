// Package wallet manages wallets: named pots of a user's money, each with
// its own ledger account.
package wallet

import (
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Deps struct {
	DB        database.Querier
	UoW       contracts.UnitOfWork
	Ledger    contracts.Ledger
	Auditor   contracts.Auditor
	Clock     contracts.Clock
	IDs       contracts.IDGenerator
	Verifier  contracts.SessionVerifier
	Responder *httpx.Responder
}

type Module struct {
	service *Service
	handler *Handler
}

func New(d Deps) *Module {
	s := &Service{store: &store{db: d.DB}, uow: d.UoW, ledger: d.Ledger, auditor: d.Auditor, clock: d.Clock, newID: d.IDs}
	return &Module{service: s, handler: &Handler{service: s, verifier: d.Verifier, res: d.Responder}}
}

// Wallets is for modules that need a user's wallets.
func (m *Module) Wallets() contracts.Wallets { return m.service }

// AddDeleteGuard lets a module block deleting a wallet it depends on.
func (m *Module) AddDeleteGuard(g contracts.WalletGuard) { m.service.AddDeleteGuard(g) }

func (m *Module) RegisterRoutes(mux httpx.Routes) {
	authed := httpx.RequireAuth(m.handler.verifier, m.handler.res)
	mux.Handle("GET /v1/wallets/categories", authed(http.HandlerFunc(m.handler.handleCategories)))
	mux.Handle("POST /v1/wallets", authed(http.HandlerFunc(m.handler.handleCreate)))
	mux.Handle("GET /v1/wallets", authed(http.HandlerFunc(m.handler.handleList)))
	mux.Handle("GET /v1/wallets/{id}", authed(http.HandlerFunc(m.handler.handleGet)))
	mux.Handle("PATCH /v1/wallets/{id}", authed(http.HandlerFunc(m.handler.handleUpdate)))
	mux.Handle("DELETE /v1/wallets/{id}", authed(http.HandlerFunc(m.handler.handleDelete)))
}
