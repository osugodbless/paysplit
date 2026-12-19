// Package salary opens each user's dedicated salary account at the payment
// provider and shows it with its balance.
package salary

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Deps struct {
	DB       database.Querier
	UoW      contracts.UnitOfWork
	Ledger   contracts.Ledger
	Payments contracts.PaymentProvider
	// Closer deactivates the provider account of a closed salary account.
	Closer      contracts.DedicatedAccountCloser
	Eligibility contracts.Eligibility
	Profiles    contracts.ProfileSource
	Auditor     contracts.Auditor
	Notifier    contracts.Notifier
	History     contracts.TransactionRecorder
	Clock       contracts.Clock
	IDs         contracts.IDGenerator
	Verifier    contracts.SessionVerifier
	Responder   *httpx.Responder
	Log         *slog.Logger
}

type Module struct {
	service *Service
	handler *Handler
}

func New(d Deps) *Module {
	s := &Service{store: &store{db: d.DB}, uow: d.UoW, ledger: d.Ledger, payments: d.Payments, closer: d.Closer, eligibility: d.Eligibility,
		profiles: d.Profiles, auditor: d.Auditor, notifier: d.Notifier, history: d.History, clock: d.Clock, ids: d.IDs, log: d.Log}
	return &Module{service: s, handler: &Handler{service: s, verifier: d.Verifier, res: d.Responder}}
}

func (m *Module) RegisterRoutes(mux httpx.Routes) {
	authed := httpx.RequireCustomer(m.handler.verifier, m.handler.res)
	mux.Handle("GET /v1/salary-account", authed(http.HandlerFunc(m.handler.handleGet)))
	mux.Handle("POST /v1/salary-account", authed(http.HandlerFunc(m.handler.handleOpen)))
}

// ApprovalListener opens the salary account as soon as a user is approved.
func (m *Module) ApprovalListener() contracts.KYCApprovalListener { return m.service }

// PayinHandler records salary pay-ins; register it for PayinEvent.
func (m *Module) PayinHandler() contracts.WebhookHandler { return m.service }

// Accounts reads salary accounts and their incomes for other modules.
func (m *Module) Accounts() contracts.SalaryAccounts { return accounts{m.service} }

// Incomes lets split runs take incomes.
func (m *Module) Incomes() contracts.SalaryIncomes { return incomes{m.service} }

// AddIncomeListener lets a module act on each new income, such as
// splitting it. Call it while wiring, before serving.
func (m *Module) AddIncomeListener(l contracts.IncomeListener) {
	m.service.incomeListeners = append(m.service.incomeListeners, l)
}

// ClosureListener closes the salary account with the user's account.
func (m *Module) ClosureListener() contracts.ClosureListener { return m.service }

// ReopenListener reopens the salary account with the user's account.
func (m *Module) ReopenListener() contracts.ReopenListener { return m.service }

// ClosureCheck blocks a closure while salary is waiting to be split.
func (m *Module) ClosureCheck() contracts.ClosureCheck { return m.service }

// Deactivator deactivates closed salary accounts at the provider.
func (m *Module) Deactivator() *Deactivator { return &Deactivator{s: m.service, log: m.service.log} }

// OnboardingCheck reports the salary_account step, done once active.
func (m *Module) OnboardingCheck() contracts.OnboardingCheck { return onboarding{m.service} }

type onboarding struct{ s *Service }

func (onboarding) Step() string { return contracts.StepSalaryAccount }

func (o onboarding) StepDone(ctx context.Context, userID uuid.UUID) (bool, error) {
	a, err := o.s.store.get(ctx, userID)
	return err == nil && a.Status == contracts.SalaryAccountActive, err
}

// Directory gives admin views salary accounts and receipts across users.
func (m *Module) Directory() contracts.SalaryDirectory { return directory{m.service} }

// IncomeDirectory gives admin views every confirmed salary receipt.
func (m *Module) IncomeDirectory() contracts.SalaryIncomeDirectory { return directory{m.service} }
