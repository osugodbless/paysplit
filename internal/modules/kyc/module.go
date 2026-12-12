// Package kyc tracks each user's identity verification status and decides
// which financial actions they may take.
package kyc

import (
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Deps struct {
	DB        database.Querier
	UoW       contracts.UnitOfWork
	Auditor   contracts.Auditor
	Clock     contracts.Clock
	Verifier  contracts.SessionVerifier
	Responder *httpx.Responder
}

type Module struct {
	service *Service
	handler *Handler
}

func New(d Deps) *Module {
	s := &Service{store: &store{db: d.DB}, uow: d.UoW, auditor: d.Auditor, clock: d.Clock}
	return &Module{service: s, handler: &Handler{service: s, verifier: d.Verifier, res: d.Responder}}
}

// KYC is for the modules that run verification checks.
func (m *Module) KYC() contracts.KYC { return m.service }

// Eligibility is for every module with a restricted financial action.
func (m *Module) Eligibility() contracts.Eligibility { return m.service }

func (m *Module) RegisterRoutes(mux httpx.Routes) {
	authed := httpx.RequireAuth(m.handler.verifier, m.handler.res)
	mux.Handle("GET /v1/kyc/status", authed(http.HandlerFunc(m.handler.handleStatus)))
}
