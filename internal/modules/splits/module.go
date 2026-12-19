// Package splits shares each salary income out by the user's active rules:
// wallets are paid at once, beneficiary money is held for its transfer.
package splits

import (
	"log/slog"
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Deps struct {
	DB            database.Querier
	UoW           contracts.UnitOfWork
	Ledger        contracts.Ledger
	Incomes       contracts.SalaryIncomes
	Rules         contracts.RuleLocker
	Wallets       contracts.Wallets
	Beneficiaries contracts.Beneficiaries
	// Payouts sends each pending beneficiary item's held money.
	Payouts contracts.Payouts
	// PayoutStatuses reports each payout's latest attempt for run details.
	PayoutStatuses contracts.PayoutStatuses
	Notifier       contracts.Notifier
	History        contracts.TransactionRecorder
	Eligibility    contracts.Eligibility
	Allocate       contracts.Allocator
	Auditor        contracts.Auditor
	Clock          contracts.Clock
	IDs            contracts.IDGenerator
	Log            *slog.Logger
	Sessions       contracts.SessionVerifier
	Responder      *httpx.Responder
	Idempotency    contracts.Idempotency
}

type Module struct {
	service *Service
	handler *Handler
	idem    contracts.Idempotency
}

func New(d Deps) *Module {
	s := &Service{store: &store{db: d.DB}, uow: d.UoW, ledger: d.Ledger, incomes: d.Incomes,
		rules: d.Rules, wallets: d.Wallets, beneficiaries: d.Beneficiaries, payouts: d.Payouts, statuses: d.PayoutStatuses, notifier: d.Notifier, history: d.History, eligibility: d.Eligibility,
		allocate: d.Allocate, auditor: d.Auditor, clock: d.Clock, ids: d.IDs, log: d.Log}
	return &Module{service: s, idem: d.Idempotency, handler: &Handler{service: s, sessions: d.Sessions, res: d.Responder}}
}

func (m *Module) RegisterRoutes(mux httpx.Routes) {
	authed := httpx.RequireCustomer(m.handler.sessions, m.handler.res)
	mux.Handle("GET /v1/splits/run-now", authed(http.HandlerFunc(m.handler.handlePreview)))
	mux.Handle("POST /v1/splits/run-now", authed(m.idem.Wrap(http.HandlerFunc(m.handler.handleRunNow))))
	mux.Handle("GET /v1/splits", authed(http.HandlerFunc(m.handler.handleList)))
	mux.Handle("GET /v1/splits/{id}", authed(http.HandlerFunc(m.handler.handleGet)))
}

// IncomeListener splits each new salary income as it arrives.
func (m *Module) IncomeListener() contracts.IncomeListener { return m.service }

// PayoutOutcomes settles split items as their beneficiary payouts end.
func (m *Module) PayoutOutcomes() contracts.PayoutOutcomes { return m.service }

// Runs gives admin views the runs of salary receipts.
func (m *Module) Runs() contracts.SplitRunReader { return m.service }
