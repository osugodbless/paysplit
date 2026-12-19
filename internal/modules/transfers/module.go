// Package transfers sends beneficiary payouts through the payment provider:
// each split item's held money is queued, checked against the user's KYC
// and limits, and sent once, with one reference per attempt. Outcome
// events settle each transfer by the status the provider reports.
package transfers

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
	Sender      contracts.TransferSender
	Verifier    contracts.TransferVerifier
	Eligibility contracts.Eligibility
	Auditor     contracts.Auditor
	Notifier    contracts.Notifier
	History     contracts.TransactionRecorder
	Clock       contracts.Clock
	IDs         contracts.IDGenerator
	Log         *slog.Logger
	Sessions    contracts.SessionVerifier
	Responder   *httpx.Responder
}

type Module struct {
	service *Service
	handler *Handler
}

func New(d Deps) *Module {
	s := &Service{store: &store{db: d.DB}, uow: d.UoW, sender: d.Sender, verifier: d.Verifier, eligibility: d.Eligibility,
		auditor: d.Auditor, notifier: d.Notifier, history: d.History, clock: d.Clock, ids: d.IDs, log: d.Log}
	return &Module{service: s, handler: &Handler{service: s, sessions: d.Sessions, res: d.Responder}}
}

func (m *Module) RegisterRoutes(mux httpx.Routes) {
	admin := httpx.RequireAuth(m.handler.sessions, m.handler.res)(
		httpx.RequireRole(contracts.RoleAdmin, contracts.ErrAdminRequired, m.handler.res)(
			http.HandlerFunc(m.handler.handleReconcile)))
	mux.Handle("POST /v1/admin/transfers/reconcile", admin)
}

// Reconciler checks uncertain transfers with the provider in the background.
func (m *Module) Reconciler() *Reconciler { return &Reconciler{s: m.service, log: m.service.log} }

// Payouts queues beneficiary payouts.
func (m *Module) Payouts() contracts.Payouts { return m.service }

// PayoutStatuses reports each split item's latest payout attempt.
func (m *Module) PayoutStatuses() contracts.PayoutStatuses { return m.service }

// SetPayoutOutcomes sets where failed payouts are settled. Splits queues
// payouts and settles them, so it is set after both modules are built and
// before the worker runs.
func (m *Module) SetPayoutOutcomes(o contracts.PayoutOutcomes) { m.service.outcomes = o }

// OutcomeHandler settles transfers from the provider's outcome events;
// register it for EventSucceeded, EventFailed and EventReversed.
func (m *Module) OutcomeHandler() contracts.WebhookHandler { return m.service }

// Worker sends queued transfers in the background.
func (m *Module) Worker() *Worker { return &Worker{s: m.service, log: m.service.log} }

// ClosureCheck blocks an account from closing while a transfer is on its
// way.
func (m *Module) ClosureCheck() contracts.ClosureCheck { return m.service }

// SettledCheck re-verifies recently settled transfers with the provider
// for the reconciliation job.
func (m *Module) SettledCheck() contracts.ReconciliationCheck { return settledCheck{s: m.service} }
