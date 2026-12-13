package reporting

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// recentActivity is how many transactions the dashboard shows.
const recentActivity = 5

const expectedNote = "Expected dates are estimates from your salary day, not confirmed payments."

// Sources are the other modules the dashboard reads. They are set once
// while wiring, because those modules write the history this one keeps.
type Sources struct {
	Profiles    contracts.ProfileSource
	Eligibility contracts.Eligibility
	Salary      contracts.SalaryAccounts
	Incomes     contracts.UnsplitIncomeSource
	Wallets     contracts.WalletLister
	Rules       contracts.RuleReader
}

func (s Sources) complete() bool {
	return s.Profiles != nil && s.Eligibility != nil && s.Salary != nil && s.Incomes != nil && s.Wallets != nil &&
		s.Rules != nil
}

var errNoSources = errors.New("dashboard sources not wired")

// Dashboard summarises the user's money for month (in Lagos time), in one
// read-only snapshot so balances and totals agree with each other.
func (s *Service) Dashboard(ctx context.Context, p contracts.Principal, month time.Time) (contracts.DashboardResponse, error) {
	if !s.sources.complete() {
		return contracts.DashboardResponse{}, errNoSources
	}
	if month.IsZero() {
		month = s.now()
	}
	var out contracts.DashboardResponse
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.snapshot(ctx); err != nil {
			return err
		}
		var err error
		out, err = s.dashboard(ctx, p, month)
		return err
	})
	if err != nil {
		return contracts.DashboardResponse{}, fmt.Errorf("dashboard: %w", err)
	}
	return out, nil
}

func (s *Service) dashboard(ctx context.Context, p contracts.Principal, month time.Time) (contracts.DashboardResponse, error) {
	src := s.sources
	out := contracts.DashboardResponse{Expected: contracts.DashboardExpected{Note: expectedNote}}
	profile, err := src.Profiles.Profile(ctx, p)
	if err != nil {
		return out, fmt.Errorf("profile: %w", err)
	}
	eligible, err := src.Eligibility.Eligibility(ctx, p.UserID)
	if err != nil {
		return out, fmt.Errorf("eligibility: %w", err)
	}
	if out.SalaryAccount, err = src.Salary.Account(ctx, p.UserID); err != nil {
		return out, fmt.Errorf("salary account: %w", err)
	}
	out.RemainingSalary = out.SalaryAccount.Balance
	wallets, err := src.Wallets.ListWallets(ctx, p.UserID)
	if err != nil {
		return out, fmt.Errorf("wallets: %w", err)
	}
	out.Wallets = make([]contracts.DashboardWallet, len(wallets))
	for i, w := range wallets {
		out.Wallets[i] = contracts.DashboardWallet{ID: w.ID, Name: w.Name, Category: w.Category, Balance: w.Balance,
			TargetAmount: w.TargetAmount}
		out.WalletTotal += w.Balance
	}
	rules, err := src.Rules.ActiveRules(ctx, p.UserID)
	if err != nil {
		return out, fmt.Errorf("active rules: %w", err)
	}
	unsplit, err := src.Incomes.UnsplitIncomes(ctx, p.UserID, contracts.MaxRunNowIncomes+1)
	if err != nil {
		return out, fmt.Errorf("unsplit incomes: %w", err)
	}

	from, to := monthBounds(month)
	t, err := s.store.totals(ctx, p.UserID, from, to)
	if err != nil {
		return out, err
	}
	out.Period = period(from, to)
	out.SalaryReceived, out.AllocatedToWallets, out.SentToBeneficiaries = t.received, t.toWallets, t.toBeneficiaries
	out.TotalAllocated = t.toWallets + t.toBeneficiaries
	out.PendingTransfers, out.PendingTransfersCount = t.pending, t.pendingCount

	recent, err := s.store.list(ctx, p.UserID, contracts.TransactionFilter{Limit: recentActivity})
	if err != nil {
		return out, err
	}
	out.RecentActivity = make([]contracts.TransactionResponse, len(recent))
	for i, r := range recent {
		out.RecentActivity[i] = r.response()
	}

	active := out.SalaryAccount.Status == contracts.SalaryAccountActive
	if profile.NextSalaryDate != nil {
		d := profile.NextSalaryDate.In(lagos).Format(time.DateOnly)
		out.Expected.SalaryDate = &d
		if eligible.CanUseFinancialActions && active && len(rules) > 0 {
			out.Expected.SplitDate = &d
		}
	}
	out.RunNow = contracts.DashboardRunNow{UnsplitIncomes: min(len(unsplit), contracts.MaxRunNowIncomes),
		More: len(unsplit) > contracts.MaxRunNowIncomes}
	out.RunNow.Available = eligible.CanUseFinancialActions && active && len(rules) > 0 && len(unsplit) > 0 &&
		out.SalaryAccount.Balance > 0
	out.Prompts = prompts(profile, eligible, out.SalaryAccount, len(rules), out.RunNow)
	return out, nil
}

// prompts lists what the user should do next, most important first.
func prompts(p *contracts.Profile, e contracts.EligibilityStatus, a contracts.SalaryAccountResponse, rules int,
	run contracts.DashboardRunNow) []contracts.DashboardPrompt {
	out := []contracts.DashboardPrompt{}
	add := func(code, msg string) { out = append(out, contracts.DashboardPrompt{Code: code, Message: msg}) }
	for _, st := range p.Onboarding.Steps {
		if st.Name == contracts.StepProfile && !st.Done {
			add("complete_profile", "Add your country and phone number to your profile.")
		}
	}
	switch {
	case e.CanUseFinancialActions:
	case e.Status == contracts.KYCPendingReview:
		add("identity_in_review", "We're reviewing your identity check. We'll let you know when it's done.")
	default:
		add("verify_identity", "Verify your identity with your BVN or NIN to receive salary and run splits.")
	}
	if e.CanUseFinancialActions {
		switch a.Status {
		case contracts.SalaryAccountNotStarted:
			add("open_salary_account", "Open your salary account so your employer can pay you.")
		case contracts.SalaryAccountFailed:
			msg := "We couldn't open your salary account. Try again."
			if a.Reason != "" {
				msg = "We couldn't open your salary account: " + a.Reason + ". Try again."
			}
			add("open_salary_account", msg)
		case contracts.SalaryAccountPending:
			add("salary_account_pending", "Your salary account is being opened.")
		}
	}
	if p.User.SalaryDay == 0 {
		add("set_salary_day", "Set the day your salary usually arrives to see when to expect it.")
	}
	if rules == 0 {
		add("create_split_rule", "Create and activate a split rule to send your salary to wallets and beneficiaries.")
	}
	if run.Available {
		add("run_now", fmt.Sprintf("You have salary waiting to be split (%d payment%s). Use Run Now to split it.",
			run.UnsplitIncomes, plural(run.UnsplitIncomes, run.More)))
	}
	return out
}

func plural(n int, more bool) string {
	if n == 1 && !more {
		return ""
	}
	return "s"
}

// monthBounds returns the start of month in Lagos and the start of the next.
func monthBounds(month time.Time) (time.Time, time.Time) {
	m := month.In(lagos)
	from := time.Date(m.Year(), m.Month(), 1, 0, 0, 0, 0, lagos)
	return from, from.AddDate(0, 1, 0)
}

func period(from, to time.Time) contracts.DashboardPeriod {
	return contracts.DashboardPeriod{Month: from.Format("2006-01"), From: from.Format(time.DateOnly),
		To: to.AddDate(0, 0, -1).Format(time.DateOnly), Label: from.Format("January 2006")}
}

// totals are a user's history sums for the dashboard.
type totals struct {
	received, toWallets, toBeneficiaries, pending int64
	pendingCount                                  int
}
