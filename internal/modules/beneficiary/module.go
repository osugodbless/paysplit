// Package beneficiary manages beneficiaries: bank accounts a user sends
// money to, confirmed with the bank and registered as transfer recipients.
package beneficiary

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
	Payments  contracts.PaymentProvider
	Auditor   contracts.Auditor
	Clock     contracts.Clock
	IDs       contracts.IDGenerator
	Verifier  contracts.SessionVerifier
	Responder *httpx.Responder
	// Log nil discards the logs.
	Log *slog.Logger
}

type Module struct {
	service *Service
	handler *Handler
}

func New(d Deps) *Module {
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	s := &Service{store: &store{db: d.DB}, uow: d.UoW, payments: d.Payments, auditor: d.Auditor, clock: d.Clock, newID: d.IDs,
		log: d.Log}
	return &Module{service: s, handler: &Handler{service: s, verifier: d.Verifier, res: d.Responder}}
}

// Beneficiaries is for modules that need a user's beneficiaries.
func (m *Module) Beneficiaries() contracts.Beneficiaries { return m.service }

// AddDeleteGuard lets a module block deleting a beneficiary it depends on.
func (m *Module) AddDeleteGuard(g contracts.BeneficiaryGuard) { m.service.AddDeleteGuard(g) }

// SetRuleSource lets the rules module show which rule pays a beneficiary.
func (m *Module) SetRuleSource(src contracts.BeneficiaryRuleSource) { m.service.SetRuleSource(src) }

// SetTransferSource lets the transfers module list a beneficiary's transfers.
func (m *Module) SetTransferSource(src contracts.BeneficiaryTransferSource) {
	m.service.SetTransferSource(src)
}

func (m *Module) RegisterRoutes(mux httpx.Routes) {
	authed := httpx.RequireCustomer(m.handler.verifier, m.handler.res)
	mux.Handle("GET /v1/banks", authed(http.HandlerFunc(m.handler.handleBanks)))
	mux.Handle("GET /v1/beneficiaries/categories", authed(http.HandlerFunc(m.handler.handleCategories)))
	mux.Handle("POST /v1/beneficiaries/resolve", authed(http.HandlerFunc(m.handler.handleResolve)))
	mux.Handle("POST /v1/beneficiaries", authed(http.HandlerFunc(m.handler.handleCreate)))
	mux.Handle("GET /v1/beneficiaries", authed(http.HandlerFunc(m.handler.handleList)))
	mux.Handle("GET /v1/beneficiaries/{id}", authed(http.HandlerFunc(m.handler.handleGet)))
	mux.Handle("PATCH /v1/beneficiaries/{id}", authed(http.HandlerFunc(m.handler.handleUpdate)))
	mux.Handle("DELETE /v1/beneficiaries/{id}", authed(http.HandlerFunc(m.handler.handleDelete)))
}

// Lister gives admin views a user's beneficiaries, account numbers masked.
func (m *Module) Lister() contracts.BeneficiaryLister { return m.service }
