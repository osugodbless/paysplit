// Package payins lets admins send test salary pay-ins to eligible users
// through the payment provider, and follow each to its recorded income.
package payins

import (
	"log/slog"
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Deps struct {
	DB          database.Querier
	UoW         contracts.UnitOfWork
	Profiles    contracts.ProfileSource
	Eligibility contracts.Eligibility
	Salary      contracts.SalaryAccounts
	KYC         contracts.KYCDirectory
	Salaries    contracts.SalaryDirectory
	Rules       contracts.RuleReader
	Runs        contracts.SplitRunReader
	Charges     contracts.TestPayins
	// Payments verifies a charge whose income hasn't arrived yet.
	Payments    contracts.PaymentProvider
	Idempotency contracts.Idempotency
	Auditor     contracts.Auditor
	Clock       contracts.Clock
	IDs         contracts.IDGenerator
	Verifier    contracts.SessionVerifier
	Responder   *httpx.Responder
	Log         *slog.Logger
}

type Module struct {
	service *Service
	handler *Handler
	idem    contracts.Idempotency
}

func New(d Deps) *Module {
	s := &Service{store: &store{db: d.DB}, uow: d.UoW, profiles: d.Profiles, eligibility: d.Eligibility, salary: d.Salary,
		kyc: d.KYC, salaries: d.Salaries, rules: d.Rules, runs: d.Runs, charges: d.Charges, payments: d.Payments, auditor: d.Auditor, clock: d.Clock, ids: d.IDs, log: d.Log}
	return &Module{service: s, idem: d.Idempotency, handler: &Handler{service: s, verifier: d.Verifier, res: d.Responder}}
}

func (m *Module) RegisterRoutes(mux httpx.Routes) {
	admin := func(h http.Handler) http.Handler {
		return httpx.RequireAuth(m.handler.verifier, m.handler.res)(
			httpx.RequireRole(contracts.RoleAdmin, contracts.ErrAdminRequired, m.handler.res)(h))
	}
	mux.Handle("GET /v1/admin/users/{id}/payin-eligibility", admin(http.HandlerFunc(m.handler.handleEligibility)))
	mux.Handle("POST /v1/admin/payins", admin(m.idem.Wrap(http.HandlerFunc(m.handler.handleCreate))))
	mux.Handle("GET /v1/admin/payins", admin(http.HandlerFunc(m.handler.handleList)))
	mux.Handle("GET /v1/admin/payins/{id}", admin(http.HandlerFunc(m.handler.handleGet)))
}

// Statuses checks many customers at once by the pay-in rule.
func (m *Module) Statuses() contracts.PayinEligibilities { return m.service }
