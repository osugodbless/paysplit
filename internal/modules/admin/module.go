// Package admin serves the admin views that bring several modules
// together: platform totals, customers with their configuration and split
// history, and salary transactions across customers. It
// owns no tables; every read goes through another module's contract.
package admin

import (
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Deps struct {
	Customers contracts.CustomerDirectory
	KYC       contracts.KYCDirectory
	Salaries  contracts.SalaryDirectory
	Accounts  contracts.SalaryAccounts
	Payins    contracts.PayinEligibilities
	Incomes   contracts.SalaryIncomeDirectory
	Runs      contracts.SplitRunReader
	Wallets   contracts.WalletLister
	Payees    contracts.BeneficiaryLister
	Rules     contracts.RuleHistory
	Verifier  contracts.SessionVerifier
	Responder *httpx.Responder
}

type Module struct {
	handler *Handler
}

func New(d Deps) *Module {
	s := &Service{customers: d.Customers, kyc: d.KYC, salaries: d.Salaries, accounts: d.Accounts, payins: d.Payins,
		incomes: d.Incomes, runs: d.Runs, wallets: d.Wallets, payees: d.Payees, rules: d.Rules}
	return &Module{handler: &Handler{service: s, verifier: d.Verifier, res: d.Responder}}
}

func (m *Module) RegisterRoutes(mux httpx.Routes) {
	admin := func(f http.HandlerFunc) http.Handler {
		return httpx.RequireAuth(m.handler.verifier, m.handler.res)(
			httpx.RequireRole(contracts.RoleAdmin, contracts.ErrAdminRequired, m.handler.res)(f))
	}
	mux.Handle("GET /v1/admin/stats", admin(m.handler.handleStats))
	mux.Handle("GET /v1/admin/users", admin(m.handler.handleList))
	mux.Handle("GET /v1/admin/users/{id}", admin(m.handler.handleGet))
	mux.Handle("GET /v1/admin/users/{id}/configuration", admin(m.handler.handleConfiguration))
	mux.Handle("GET /v1/admin/users/{id}/splits", admin(m.handler.handleSplits))
	mux.Handle("GET /v1/admin/salary-transactions", admin(m.handler.handleListSalary))
	mux.Handle("GET /v1/admin/salary-transactions/{id}", admin(m.handler.handleGetSalary))
}
