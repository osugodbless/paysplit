package app

import (
	"context"
	"encoding/hex"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/modules/admin"
	"github.com/osugodbless/paysplit/internal/modules/audit"
	"github.com/osugodbless/paysplit/internal/modules/auth"
	"github.com/osugodbless/paysplit/internal/modules/beneficiary"
	"github.com/osugodbless/paysplit/internal/modules/idempotency"
	"github.com/osugodbless/paysplit/internal/modules/kyc"
	"github.com/osugodbless/paysplit/internal/modules/ledger"
	"github.com/osugodbless/paysplit/internal/modules/notify"
	"github.com/osugodbless/paysplit/internal/modules/payins"
	"github.com/osugodbless/paysplit/internal/modules/reconciliation"
	"github.com/osugodbless/paysplit/internal/modules/reporting"
	"github.com/osugodbless/paysplit/internal/modules/rules"
	"github.com/osugodbless/paysplit/internal/modules/salary"
	"github.com/osugodbless/paysplit/internal/modules/splits"
	"github.com/osugodbless/paysplit/internal/modules/splits/engine"
	"github.com/osugodbless/paysplit/internal/modules/transfers"
	"github.com/osugodbless/paysplit/internal/modules/wallet"
	"github.com/osugodbless/paysplit/internal/modules/webhooks"
	"github.com/osugodbless/paysplit/internal/platform/clock"
	"github.com/osugodbless/paysplit/internal/platform/config"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/internal/providers/mailer"
)

// wired is the dependency graph: modules in route order, and background
// workers that run until their context is done.
type wired struct {
	modules []Module
	workers []func(context.Context) error
}

// identity is nil when no verification provider is configured.
func wire(mail config.MailConfig, kycCfg config.KYCConfig, payments contracts.PaymentProvider,
	identity contracts.VerificationProvider, paystackHooks contracts.WebhookVerifier, pool *pgxpool.Pool,
	responder *httpx.Responder, logger *slog.Logger, hasher auth.PasswordHasher) (wired, error) {
	uow := database.NewUnitOfWork(pool)
	clk := clock.System{}
	ids := contracts.IDGenerator(uuid.NewV7)

	auditor := audit.New(audit.Deps{DB: pool, Clock: clk, IDs: ids}).Auditor()
	// notify reads emails through auth's directory, and auth sends through
	// notify, so the directory is built on its own first.
	notifications := notify.New(notify.Deps{
		DB: pool, UoW: uow, Clock: clk, IDs: ids,
		Users: auth.NewDirectory(pool), Mailer: newMailer(mail, logger), Log: logger,
	})
	accounts := auth.New(auth.Deps{
		Responder: responder, DB: pool, UoW: uow, Hasher: hasher,
		Notifier: notifications.Notifier(), Auditor: auditor, Clock: clk, IDs: ids,
	})

	// Money routes wrap their handlers in keys.Middleware().
	keys := idempotency.New(idempotency.Deps{
		DB: pool, UoW: uow, Clock: clk, IDs: ids, Responder: responder, Log: logger,
	})

	ledgers := ledger.New(ledger.Deps{DB: pool, UoW: uow, Clock: clk, IDs: ids})
	books := ledgers.Ledger()
	// Modules that move money write the transaction history as they do;
	// receipts are checked against the ledger.
	history := reporting.New(reporting.Deps{
		DB: pool, Ledger: books, UoW: uow, Clock: clk, IDs: ids, Sessions: accounts.SessionVerifier(), Responder: responder,
		Notifier: notifications.Notifier(), Calendar: accounts.SalaryCalendar(), Auditor: auditor, Log: logger,
	})
	wallets := wallet.New(wallet.Deps{
		DB: pool, UoW: uow, Ledger: books, Auditor: auditor, Clock: clk, IDs: ids,
		Verifier: accounts.SessionVerifier(), Responder: responder,
	})

	beneficiaries := beneficiary.New(beneficiary.Deps{
		DB: pool, UoW: uow, Payments: payments, Auditor: auditor, Clock: clk, IDs: ids,
		Verifier: accounts.SessionVerifier(), Responder: responder,
	})

	hashKey, err := hex.DecodeString(kycCfg.IdentityHashKey.Reveal())
	if err != nil {
		return wired{}, fmt.Errorf("wire kyc: identity hash key: %w", err)
	}
	verification := kyc.New(kyc.Deps{
		DB: pool, UoW: uow, Auditor: auditor, Notifier: notifications.Notifier(), Clock: clk, IDs: ids,
		Verifier: accounts.SessionVerifier(), Responder: responder,
		Identity:        kyc.NewRouter(map[string]contracts.VerificationProvider{"NG": identity}),
		Profiles:        accounts.Profiles(),
		IdentityHashKey: hashKey,
		RequireLiveness: kycCfg.RequireLiveness,
	})
	if err := accounts.AddOnboardingCheck(verification.OnboardingCheck()); err != nil {
		return wired{}, fmt.Errorf("wire kyc onboarding: %w", err)
	}

	splitRules := rules.New(rules.Deps{
		DB: pool, UoW: uow, Wallets: wallets.Wallets(), Beneficiaries: beneficiaries.Beneficiaries(), Auditor: auditor,
		Clock: clk, IDs: ids, Allocate: engine.Allocate, Eligibility: verification.Eligibility(),
		Verifier: accounts.SessionVerifier(), Responder: responder,
	})
	// An active rule keeps its wallet or beneficiary from being deleted.
	wallets.AddDeleteGuard(splitRules.WalletGuard())
	beneficiaries.AddDeleteGuard(splitRules.BeneficiaryGuard())
	// Their detail views show the rule that pays them.
	wallets.SetRuleSource(splitRules.WalletRules())
	beneficiaries.SetRuleSource(splitRules.BeneficiaryRules())

	closer, ok := payments.(contracts.DedicatedAccountCloser)
	if payments != nil && !ok {
		return wired{}, fmt.Errorf("wire salary: the payment provider can't deactivate dedicated accounts")
	}
	salaries := salary.New(salary.Deps{
		DB: pool, UoW: uow, Ledger: books, Payments: payments, Closer: closer, Eligibility: verification.Eligibility(),
		Profiles: accounts.Profiles(), Auditor: auditor, Notifier: notifications.Notifier(), History: history.Recorder(),
		Clock: clk, IDs: ids, Verifier: accounts.SessionVerifier(), Responder: responder, Log: logger,
	})
	verification.AddApprovalListener(salaries.ApprovalListener())
	sender, ok := payments.(contracts.TransferSender)
	if payments != nil && !ok {
		return wired{}, fmt.Errorf("wire transfers: the payment provider can't send transfers")
	}
	verifier, ok := payments.(contracts.TransferVerifier)
	if payments != nil && !ok {
		return wired{}, fmt.Errorf("wire transfers: the payment provider can't verify transfers")
	}
	payouts := transfers.New(transfers.Deps{
		DB: pool, UoW: uow, Sender: sender, Verifier: verifier, Eligibility: verification.Eligibility(), Auditor: auditor,
		Notifier: notifications.Notifier(), History: history.Recorder(), Clock: clk, IDs: ids, Log: logger,
		Sessions: accounts.SessionVerifier(), Responder: responder,
	})
	// Each new income is split by the user's active rules once it commits;
	// beneficiary shares are queued as transfers in the same transaction.
	splitRuns := splits.New(splits.Deps{
		DB: pool, UoW: uow, Ledger: books, Incomes: salaries.Incomes(), Rules: splitRules.Locker(),
		Wallets: wallets.Wallets(), Beneficiaries: beneficiaries.Beneficiaries(), Payouts: payouts.Payouts(), PayoutStatuses: payouts.PayoutStatuses(), Notifier: notifications.Notifier(),
		History: history.Recorder(), Eligibility: verification.Eligibility(), Allocate: engine.Allocate, Auditor: auditor, Clock: clk, IDs: ids, Log: logger,
		Sessions: accounts.SessionVerifier(), Responder: responder, Idempotency: keys.Middleware(),
	})
	// The dashboard reads the modules that write the history.
	history.SetSources(reporting.Sources{
		Profiles: accounts.Profiles(), Eligibility: verification.Eligibility(), Salary: salaries.Accounts(),
		Incomes: salaries.Incomes(), Wallets: wallets.Lister(), Rules: splitRules.Reader(),
	})
	salaries.AddIncomeListener(splitRuns.IncomeListener())
	// A payout that is not sent returns its money through the split.
	payouts.SetPayoutOutcomes(splitRuns.PayoutOutcomes())
	if err := accounts.AddOnboardingCheck(salaries.OnboardingCheck()); err != nil {
		return wired{}, fmt.Errorf("wire salary onboarding: %w", err)
	}
	// Closing an account takes the salary lock, then the rules lock, then
	// asks what is left: money, transfers on their way, unsplit salary.
	accounts.AddClosureListener(salaries.ClosureListener())
	accounts.AddClosureListener(splitRules.ClosureListener())
	// Reopening releases the salary account; the rules stay paused for the
	// user to resume.
	accounts.AddReopenListener(salaries.ReopenListener())
	accounts.AddClosureCheck(ledgers.ClosureCheck())
	accounts.AddClosureCheck(payouts.ClosureCheck())
	accounts.AddClosureCheck(salaries.ClosureCheck())

	hooks := webhooks.New(webhooks.Deps{
		DB: pool, Verifiers: map[string]contracts.WebhookVerifier{webhooks.ProviderPaystack: paystackHooks},
		Clock: clk, IDs: ids, Responder: responder, Log: logger,
	})
	if err := hooks.Handle(webhooks.ProviderPaystack, salary.PayinEvent, salaries.PayinHandler()); err != nil {
		return wired{}, fmt.Errorf("wire salary pay-ins: %w", err)
	}
	for _, event := range []string{transfers.EventSucceeded, transfers.EventFailed, transfers.EventReversed} {
		if err := hooks.Handle(webhooks.ProviderPaystack, event, payouts.OutcomeHandler()); err != nil {
			return wired{}, fmt.Errorf("wire transfer outcomes: %w", err)
		}
	}

	// The Paystack client only ever holds a test key, so it can charge test
	// pay-ins.
	charges, ok := payments.(contracts.TestPayins)
	if payments != nil && !ok {
		return wired{}, fmt.Errorf("wire pay-ins: the payment provider can't charge test pay-ins")
	}
	testPayins := payins.New(payins.Deps{
		DB: pool, UoW: uow, Profiles: accounts.Profiles(), Eligibility: verification.Eligibility(),
		Salary: salaries.Accounts(), KYC: verification.Directory(), Salaries: salaries.Directory(),
		Rules: splitRules.Reader(), Runs: splitRuns.Runs(), Charges: charges, Payments: payments,
		Idempotency: keys.Middleware(), Auditor: auditor, Clock: clk, IDs: ids,
		Verifier: accounts.SessionVerifier(), Responder: responder, Log: logger,
	})

	adminViews := admin.New(admin.Deps{
		Customers: accounts.Customers(), KYC: verification.Directory(), Salaries: salaries.Directory(),
		Accounts: salaries.Accounts(), Payins: testPayins.Statuses(), Incomes: salaries.IncomeDirectory(), Runs: splitRuns.Runs(),
		Wallets: wallets.Lister(), Payees: beneficiaries.Lister(), Rules: splitRules.History(),
		Verifier: accounts.SessionVerifier(), Responder: responder,
	})

	checks := reconciliation.New(reconciliation.Deps{
		DB: pool, UoW: uow, Checks: []contracts.ReconciliationCheck{ledgers.IntegrityCheck(), payouts.SettledCheck()},
		Auditor: auditor, Clock: clk, IDs: ids, Log: logger, Verifier: accounts.SessionVerifier(), Responder: responder,
	})

	return wired{
		modules: []Module{accounts, verification, salaries, wallets, beneficiaries, splitRules, splitRuns, testPayins, payouts,
			history, hooks, notifications.Inbox(accounts.SessionVerifier(), responder), adminViews, checks},
		workers: []func(context.Context) error{notifications.Worker().Run, keys.Worker().Run, hooks.Worker().Run,
			payouts.Worker().Run, payouts.Reconciler().Run, history.Notices().Run,
			salaries.Deactivator().Run, checks.Worker().Run},
	}, nil
}

func newMailer(cfg config.MailConfig, logger *slog.Logger) contracts.Mailer {
	if cfg.Driver == config.MailDriverResend {
		return mailer.NewResend(cfg.ResendAPIKey.Reveal(), cfg.From)
	}
	return mailer.NewLog(logger)
}
