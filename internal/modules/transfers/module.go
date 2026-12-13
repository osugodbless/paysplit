// Package transfers sends beneficiary payouts through the payment provider:
// each split item's held money is queued, checked against the user's KYC
// and limits, and sent once, with one reference per attempt.
package transfers

import (
	"log/slog"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

type Deps struct {
	DB          database.Querier
	UoW         contracts.UnitOfWork
	Sender      contracts.TransferSender
	Eligibility contracts.Eligibility
	Auditor     contracts.Auditor
	Clock       contracts.Clock
	IDs         contracts.IDGenerator
	Log         *slog.Logger
}

type Module struct {
	service *Service
}

func New(d Deps) *Module {
	return &Module{service: &Service{store: &store{db: d.DB}, uow: d.UoW, sender: d.Sender, eligibility: d.Eligibility,
		auditor: d.Auditor, clock: d.Clock, ids: d.IDs, log: d.Log}}
}

// Payouts queues beneficiary payouts.
func (m *Module) Payouts() contracts.Payouts { return m.service }

// SetPayoutOutcomes sets where failed payouts are settled. Splits queues
// payouts and settles them, so it is set after both modules are built and
// before the worker runs.
func (m *Module) SetPayoutOutcomes(o contracts.PayoutOutcomes) { m.service.outcomes = o }

// Worker sends queued transfers in the background.
func (m *Module) Worker() *Worker { return &Worker{s: m.service, log: m.service.log} }
