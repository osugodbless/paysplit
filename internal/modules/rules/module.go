// Package rules owns split rules: which wallet or beneficiary gets how much
// of each salary, and in what order.
package rules

import (
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Deps struct {
	DB            database.Querier
	UoW           contracts.UnitOfWork
	Wallets       contracts.Wallets
	Beneficiaries contracts.Beneficiaries
	Auditor       contracts.Auditor
	Clock         contracts.Clock
	IDs           contracts.IDGenerator
	// Allocate is the split engine's arithmetic, for previews.
	Allocate contracts.Allocator
	// Eligibility gates activating and resuming rules on identity
	// verification.
	Eligibility contracts.Eligibility
	Verifier    contracts.SessionVerifier
	Responder   *httpx.Responder
}

type Module struct {
	service *Service
	handler *Handler
}

func New(d Deps) *Module {
	s := &Service{store: &store{db: d.DB}, uow: d.UoW, wallets: d.Wallets, beneficiaries: d.Beneficiaries,
		auditor: d.Auditor, clock: d.Clock, ids: d.IDs, allocate: d.Allocate, eligibility: d.Eligibility}
	return &Module{service: s, handler: &Handler{service: s, verifier: d.Verifier, res: d.Responder}}
}

// WalletGuard blocks deleting a wallet an active rule pays into.
func (m *Module) WalletGuard() contracts.WalletGuard { return m.service }

// BeneficiaryGuard blocks deleting a beneficiary an active rule pays.
func (m *Module) BeneficiaryGuard() contracts.BeneficiaryGuard { return m.service }

// WalletRules finds the rule linked to a wallet, for its detail view.
func (m *Module) WalletRules() contracts.WalletRuleSource { return m.service }

// BeneficiaryRules finds the rule linked to a beneficiary, for its detail view.
func (m *Module) BeneficiaryRules() contracts.BeneficiaryRuleSource { return m.service }

// Reader lets other modules read a user's rules.
func (m *Module) Reader() contracts.RuleReader { return m.service }

// Locker gives split runs the active rules and holds them still.
func (m *Module) Locker() contracts.RuleLocker { return m.service }

func (m *Module) RegisterRoutes(mux httpx.Routes) {
	authed := httpx.RequireCustomer(m.handler.verifier, m.handler.res)
	mux.Handle("POST /v1/rules", authed(http.HandlerFunc(m.handler.handleCreate)))
	mux.Handle("GET /v1/rules", authed(http.HandlerFunc(m.handler.handleList)))
	mux.Handle("GET /v1/rules/destination", authed(http.HandlerFunc(m.handler.handleDestination)))
	mux.Handle("POST /v1/rules/preview", authed(http.HandlerFunc(m.handler.handlePreview)))
	mux.Handle("GET /v1/rules/{id}", authed(http.HandlerFunc(m.handler.handleGet)))
	mux.Handle("PATCH /v1/rules/{id}/priority", authed(http.HandlerFunc(m.handler.handlePriority)))
	mux.Handle("POST /v1/rules/{id}/activate", authed(http.HandlerFunc(m.handler.handleActivate)))
	mux.Handle("POST /v1/rules/{id}/pause", authed(http.HandlerFunc(m.handler.handlePause)))
	mux.Handle("POST /v1/rules/{id}/resume", authed(http.HandlerFunc(m.handler.handleResume)))
	mux.Handle("DELETE /v1/rules/{id}", authed(http.HandlerFunc(m.handler.handleDelete)))
}

// ClosureListener pauses the user's active rules when the account closes.
func (m *Module) ClosureListener() contracts.ClosureListener { return m.service }

// History gives admin views every rule a user has had.
func (m *Module) History() contracts.RuleHistory { return m.service }
