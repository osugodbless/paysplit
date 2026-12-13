// Package splits shares each salary income out by the user's active rules:
// wallets are paid at once, beneficiary money is held for its transfer.
package splits

import (
	"log/slog"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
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
	Payouts     contracts.Payouts
	Eligibility contracts.Eligibility
	Allocate    contracts.Allocator
	Auditor     contracts.Auditor
	Clock       contracts.Clock
	IDs         contracts.IDGenerator
	Log         *slog.Logger
}

type Module struct {
	service *Service
}

func New(d Deps) *Module {
	return &Module{service: &Service{store: &store{db: d.DB}, uow: d.UoW, ledger: d.Ledger, incomes: d.Incomes,
		rules: d.Rules, wallets: d.Wallets, beneficiaries: d.Beneficiaries, payouts: d.Payouts, eligibility: d.Eligibility,
		allocate: d.Allocate, auditor: d.Auditor, clock: d.Clock, ids: d.IDs, log: d.Log}}
}

// IncomeListener splits each new salary income as it arrives.
func (m *Module) IncomeListener() contracts.IncomeListener { return m.service }

// PayoutOutcomes settles split items as their beneficiary payouts end.
func (m *Module) PayoutOutcomes() contracts.PayoutOutcomes { return m.service }
