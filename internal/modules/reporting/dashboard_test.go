package reporting

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

// fakeSources fakes every module the dashboard reads. Each read checks it runs
// inside the dashboard's read-only snapshot.
type fakeSources struct {
	db       database.Querier
	profile  contracts.Profile
	eligible contracts.EligibilityStatus
	account  contracts.SalaryAccountResponse
	unsplit  int
	wallets  []contracts.Wallet
	rules    int
	err      error
	// snapshots records what each read saw: isolation and read-only.
	snapshots []string
}

func newSources(db database.Querier) *fakeSources {
	return &fakeSources{db: db, account: contracts.SalaryAccountResponse{Status: contracts.SalaryAccountNotStarted},
		eligible: contracts.EligibilityStatus{Status: contracts.KYCNotStarted},
		profile: contracts.Profile{Onboarding: contracts.OnboardingProgress{Steps: []contracts.OnboardingStep{
			{Name: contracts.StepEmail, Done: true}, {Name: contracts.StepProfile}}}}}
}

func (s *fakeSources) all() Sources {
	return Sources{Profiles: s, Eligibility: s, Salary: s, Incomes: s, Wallets: s, Rules: s}
}

// ready makes a user who is fully set up with salary waiting to be split.
func (s *fakeSources) ready() {
	s.profile.Onboarding.Steps[1].Done = true
	s.profile.User.SalaryDay = 25
	next := time.Date(2026, 12, 24, 23, 0, 0, 0, time.UTC) // midnight on the 25th in Lagos
	s.profile.NextSalaryDate = &next
	s.eligible = contracts.EligibilityStatus{Status: contracts.KYCApproved, CanUseFinancialActions: true}
	s.account = contracts.SalaryAccountResponse{Status: contracts.SalaryAccountActive, Balance: 38_000_000}
	s.unsplit, s.rules = 1, 2
}

func (s *fakeSources) seen(ctx context.Context) error {
	var iso, ro string
	if err := database.FromContext(ctx, s.db).QueryRow(ctx,
		`SELECT current_setting('transaction_isolation'), current_setting('transaction_read_only')`).Scan(&iso, &ro); err != nil {
		return err
	}
	s.snapshots = append(s.snapshots, iso+"/"+ro)
	return s.err
}

func (s *fakeSources) Profile(ctx context.Context, _ contracts.Principal) (*contracts.Profile, error) {
	p := s.profile
	return &p, s.seen(ctx)
}

func (s *fakeSources) Eligibility(ctx context.Context, _ uuid.UUID) (contracts.EligibilityStatus, error) {
	return s.eligible, s.seen(ctx)
}

func (s *fakeSources) RequireFinancial(context.Context, uuid.UUID) error { return nil }

func (s *fakeSources) Account(ctx context.Context, _ uuid.UUID) (contracts.SalaryAccountResponse, error) {
	return s.account, s.seen(ctx)
}

func (s *fakeSources) IncomeByReference(context.Context, string) (*contracts.SalaryIncome, error) {
	return nil, nil
}

func (s *fakeSources) UnsplitIncomes(ctx context.Context, _ uuid.UUID, limit int) ([]contracts.SplitIncome, error) {
	return make([]contracts.SplitIncome, min(s.unsplit, limit)), s.seen(ctx)
}

func (s *fakeSources) ListWallets(ctx context.Context, _ uuid.UUID) ([]contracts.Wallet, error) {
	return s.wallets, s.seen(ctx)
}

func (s *fakeSources) ActiveRules(ctx context.Context, _ uuid.UUID) ([]contracts.RuleResponse, error) {
	return make([]contracts.RuleResponse, s.rules), s.seen(ctx)
}

func (e *env) dashboard(u uuid.UUID, month time.Time) contracts.DashboardResponse {
	e.t.Helper()
	d, err := e.svc.Dashboard(e.t.Context(), contracts.Principal{UserID: u}, month)
	if err != nil {
		e.t.Fatal(err)
	}
	return d
}

func allocation(user uuid.UUID, amount int64, at time.Time) contracts.HistoryEntry {
	dest := uuid.Must(uuid.NewV7())
	return contracts.HistoryEntry{UserID: user, Source: contracts.SourceSplitItem, SourceID: uuid.Must(uuid.NewV7()),
		Type: contracts.TransactionWalletAllocation, Status: contracts.TransactionSuccessful, Amount: amount,
		Reference: uuid.NewString(), Description: "Split to Rent by rule Rent", SourceName: "Salary account",
		DestinationType: contracts.DestinationWallet, DestinationID: &dest, DestinationName: "Rent", OccurredAt: at}
}

func TestDashboardTotals(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, mum := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	nov := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	// 23:30 on 30 November in UTC is already December in Lagos.
	lateNov := time.Date(2026, 11, 30, 23, 30, 0, 0, time.UTC)
	paid, failed, reversed, waiting, oldWaiting := payout(u, mum, "Mum", 2_000_000, start),
		payout(u, mum, "Mum", 1_000_000, start), payout(u, mum, "Mum", 500_000, start),
		payout(u, mum, "Mum", 3_000_000, start), payout(u, mum, "Mum", 700_000, nov)
	e.record(salary(u, 50_000_000, "T-dec", start), salary(u, 1, "T-lagos-dec", lateNov), salary(u, 30_000_000, "T-nov", nov),
		allocation(u, 10_000_000, start), allocation(u, 4_000_000, nov),
		paid, failed, reversed, waiting, oldWaiting,
		salary(uuid.Must(uuid.NewV7()), 99_000_000, "T-someone-else", start))
	for _, step := range []struct {
		x  contracts.HistoryEntry
		to contracts.TransactionStatus
	}{{paid, contracts.TransactionSuccessful}, {failed, contracts.TransactionFailed},
		{reversed, contracts.TransactionSuccessful}, {reversed, contracts.TransactionReversed},
		{waiting, contracts.TransactionRetrying}} {
		if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: step.x.Source, SourceID: step.x.SourceID,
			Status: step.to}); err != nil {
			t.Fatal(err)
		}
	}

	d := e.dashboard(u, time.Time{})
	if d.Period != (contracts.DashboardPeriod{Month: "2026-12", From: "2026-12-01", To: "2026-12-31", Label: "December 2026"}) {
		t.Errorf("period %+v", d.Period)
	}
	if d.SalaryReceived != 50_000_001 || d.AllocatedToWallets != 10_000_000 || d.SentToBeneficiaries != 2_000_000 ||
		d.TotalAllocated != 12_000_000 || d.PendingTransfers != 3_700_000 || d.PendingTransfersCount != 2 {
		t.Errorf("december %+v", d)
	}
	n := e.dashboard(u, nov)
	if n.Period.Label != "November 2026" || n.Period.To != "2026-11-30" || n.SalaryReceived != 30_000_000 ||
		n.AllocatedToWallets != 4_000_000 || n.SentToBeneficiaries != 0 || n.PendingTransfers != 3_700_000 {
		t.Errorf("november %+v", n)
	}
	if len(d.RecentActivity) != recentActivity || d.RecentActivity[0].OccurredAt.Before(d.RecentActivity[4].OccurredAt) {
		t.Errorf("recent %+v", d.RecentActivity)
	}
	for _, r := range d.RecentActivity {
		if r.Reference == "T-someone-else" {
			t.Error("another user's transaction is shown")
		}
	}
	if empty := e.dashboard(uuid.Must(uuid.NewV7()), time.Time{}); empty.SalaryReceived != 0 || empty.TotalAllocated != 0 ||
		empty.RecentActivity == nil || len(empty.RecentActivity) != 0 || empty.Wallets == nil || empty.Prompts == nil {
		t.Errorf("new user %+v", empty)
	}
}

// Moving received money into wallets or to beneficiaries is never counted
// as money received.
func TestDashboardNeverCountsAllocationsAsIncome(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, mum := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	x := payout(u, mum, "Mum", 2_000_000, start)
	e.record(allocation(u, 10_000_000, start), allocation(u, 5_000_000, start), x)
	if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: x.Source, SourceID: x.SourceID,
		Status: contracts.TransactionSuccessful}); err != nil {
		t.Fatal(err)
	}
	if d := e.dashboard(u, time.Time{}); d.SalaryReceived != 0 || d.TotalAllocated != 17_000_000 {
		t.Errorf("received %d, allocated %d", d.SalaryReceived, d.TotalAllocated)
	}
	e.record(salary(u, 50_000_000, "T-1", start))
	if d := e.dashboard(u, time.Time{}); d.SalaryReceived != 50_000_000 {
		t.Errorf("received %d", d.SalaryReceived)
	}
}

// A transfer counts as allocated only while it is successful.
func TestDashboardNeverCountsPendingAsSuccess(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	x := payout(u, uuid.Must(uuid.NewV7()), "Mum", 2_000_000, start)
	e.record(x)
	tests := []struct {
		to              contracts.TransactionStatus
		sent, inFlight  int64
		inFlightRecords int
	}{
		{"", 0, 2_000_000, 1},
		{contracts.TransactionRetrying, 0, 2_000_000, 1},
		{contracts.TransactionSuccessful, 2_000_000, 0, 0},
		{contracts.TransactionReversed, 0, 0, 0},
	}
	for _, tt := range tests {
		if tt.to != "" {
			if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: x.Source, SourceID: x.SourceID,
				Status: tt.to}); err != nil {
				t.Fatal(err)
			}
		}
		d := e.dashboard(u, time.Time{})
		if d.SentToBeneficiaries != tt.sent || d.TotalAllocated != tt.sent || d.PendingTransfers != tt.inFlight ||
			d.PendingTransfersCount != tt.inFlightRecords {
			t.Errorf("%q: sent %d, pending %d (%d)", tt.to, d.SentToBeneficiaries, d.PendingTransfers, d.PendingTransfersCount)
		}
	}
}

func TestDashboardSetup(t *testing.T) {
	t.Parallel()
	codes := func(d contracts.DashboardResponse) []string {
		var out []string
		for _, p := range d.Prompts {
			out = append(out, p.Code)
		}
		return out
	}
	tests := []struct {
		name      string
		setup     func(s *fakeSources)
		prompts   []string
		run       contracts.DashboardRunNow
		splitDate bool
	}{
		{"new user", func(*fakeSources) {},
			[]string{"complete_profile", "verify_identity", "set_salary_day", "create_split_rule"}, contracts.DashboardRunNow{}, false},
		{"identity in review", func(s *fakeSources) {
			s.profile.Onboarding.Steps[1].Done = true
			s.eligible.Status = contracts.KYCPendingReview
		}, []string{"identity_in_review", "set_salary_day", "create_split_rule"}, contracts.DashboardRunNow{}, false},
		{"verified, no salary account", func(s *fakeSources) {
			s.ready()
			s.account = contracts.SalaryAccountResponse{Status: contracts.SalaryAccountNotStarted}
		}, []string{"open_salary_account"}, contracts.DashboardRunNow{UnsplitIncomes: 1}, false},
		{"salary account being opened", func(s *fakeSources) {
			s.ready()
			s.account = contracts.SalaryAccountResponse{Status: contracts.SalaryAccountPending}
		}, []string{"salary_account_pending"}, contracts.DashboardRunNow{UnsplitIncomes: 1}, false},
		{"salary account failed", func(s *fakeSources) {
			s.ready()
			s.account = contracts.SalaryAccountResponse{Status: contracts.SalaryAccountFailed, Reason: "the bank is unavailable"}
		}, []string{"open_salary_account"}, contracts.DashboardRunNow{UnsplitIncomes: 1}, false},
		{"set up with salary waiting", func(s *fakeSources) { s.ready() },
			[]string{"run_now"}, contracts.DashboardRunNow{Available: true, UnsplitIncomes: 1}, true},
		{"nothing waiting", func(s *fakeSources) { s.ready(); s.unsplit = 0 },
			[]string{}, contracts.DashboardRunNow{}, true},
		{"salary account empty", func(s *fakeSources) { s.ready(); s.account.Balance = 0 },
			[]string{}, contracts.DashboardRunNow{UnsplitIncomes: 1}, true},
		{"no active rule", func(s *fakeSources) { s.ready(); s.rules = 0 },
			[]string{"create_split_rule"}, contracts.DashboardRunNow{UnsplitIncomes: 1}, false},
		{"more waiting than Run Now takes", func(s *fakeSources) { s.ready(); s.unsplit = 13 },
			[]string{"run_now"}, contracts.DashboardRunNow{Available: true, UnsplitIncomes: 12, More: true}, true},
		{"no salary day", func(s *fakeSources) { s.ready(); s.profile.User.SalaryDay = 0; s.profile.NextSalaryDate = nil },
			[]string{"set_salary_day", "run_now"}, contracts.DashboardRunNow{Available: true, UnsplitIncomes: 1}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			tt.setup(e.src)
			d := e.dashboard(uuid.Must(uuid.NewV7()), time.Time{})
			if got := codes(d); !slices.Equal(got, tt.prompts) {
				t.Errorf("prompts %v, want %v", got, tt.prompts)
			}
			if d.RunNow != tt.run {
				t.Errorf("run now %+v, want %+v", d.RunNow, tt.run)
			}
			wantSalary := e.src.profile.NextSalaryDate != nil
			if (d.Expected.SalaryDate != nil) != wantSalary || (d.Expected.SplitDate != nil) != tt.splitDate ||
				d.Expected.Note == "" {
				t.Errorf("expected %+v", d.Expected)
			}
			if wantSalary && *d.Expected.SalaryDate != "2026-12-25" {
				t.Errorf("salary date %s, want the Lagos date", *d.Expected.SalaryDate)
			}
			if tt.splitDate && *d.Expected.SplitDate != *d.Expected.SalaryDate {
				t.Errorf("split date %s", *d.Expected.SplitDate)
			}
			if d.RemainingSalary != d.SalaryAccount.Balance {
				t.Errorf("remaining %d, balance %d", d.RemainingSalary, d.SalaryAccount.Balance)
			}
		})
	}
}

func TestDashboardFailureMessages(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.src.ready()
	e.src.account = contracts.SalaryAccountResponse{Status: contracts.SalaryAccountFailed, Reason: "the bank is unavailable"}
	if p := e.dashboard(uuid.Must(uuid.NewV7()), time.Time{}).Prompts[0]; p.Message !=
		"We couldn't open your salary account: the bank is unavailable. Try again." {
		t.Errorf("prompt %+v", p)
	}
	e.src.unsplit = 2
	e.src.account = contracts.SalaryAccountResponse{Status: contracts.SalaryAccountActive, Balance: 1}
	if p := e.dashboard(uuid.Must(uuid.NewV7()), time.Time{}).Prompts[0]; p.Message !=
		"You have salary waiting to be split (2 payments). Use Run Now to split it." {
		t.Errorf("prompt %+v", p)
	}
}

func TestDashboardWallets(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	target := int64(50_000_000)
	e.src.wallets = []contracts.Wallet{
		{ID: uuid.Must(uuid.NewV7()), Name: "Rent", Category: "rent", Balance: 12_500_000, TargetAmount: &target},
		{ID: uuid.Must(uuid.NewV7()), Name: "Rainy day", Category: "emergency", Balance: 3},
	}
	d := e.dashboard(uuid.Must(uuid.NewV7()), time.Time{})
	if d.WalletTotal != 12_500_003 || len(d.Wallets) != 2 || d.Wallets[0].Name != "Rent" || *d.Wallets[0].TargetAmount != target ||
		d.Wallets[1].TargetAmount != nil || d.Wallets[1].ID != e.src.wallets[1].ID {
		t.Errorf("wallets %+v, total %d", d.Wallets, d.WalletTotal)
	}
}

// Every read happens in one read-only, repeatable-read snapshot, so the
// balances and totals describe the same moment.
func TestDashboardReadsOneSnapshot(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.dashboard(uuid.Must(uuid.NewV7()), time.Time{})
	if len(e.src.snapshots) != 6 {
		t.Fatalf("reads %v", e.src.snapshots)
	}
	for _, s := range e.src.snapshots {
		if s != "repeatable read/on" {
			t.Errorf("a read saw %q", s)
		}
	}
}

func TestDashboardErrors(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	boom := errors.New("boom")
	e.src.err = boom
	if _, err := e.svc.Dashboard(t.Context(), contracts.Principal{UserID: uuid.Must(uuid.NewV7())}, time.Time{}); !errors.Is(err, boom) {
		t.Errorf("source error: %v", err)
	}
	bare := New(Deps{DB: e.pool, UoW: database.NewUnitOfWork(e.pool), Clock: e.clock, IDs: uuid.NewV7})
	if _, err := bare.service.Dashboard(t.Context(), contracts.Principal{}, time.Time{}); !errors.Is(err, errNoSources) {
		t.Errorf("unwired: %v", err)
	}
}

func TestHandleDashboard(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ada := uuid.Must(uuid.NewV7())
	users := tokens{"ada": ada}
	e.record(salary(ada, 30_000_000, "T-nov", time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)))
	tests := []struct {
		target, token string
		code          int
		errCode       string
	}{
		{"/v1/dashboard", "ada", http.StatusOK, ""},
		{"/v1/dashboard?month=2026-11", "ada", http.StatusOK, ""},
		{"/v1/dashboard?month=2026-13", "ada", http.StatusBadRequest, "invalid_input"},
		{"/v1/dashboard?month=November", "ada", http.StatusBadRequest, "invalid_input"},
		{"/v1/dashboard", "", http.StatusUnauthorized, "unauthenticated"},
	}
	for _, tt := range tests {
		code, out := e.get(tt.target, tt.token, users)
		got := ""
		if out.Error != nil {
			got = out.Error.Code
		}
		if code != tt.code || got != tt.errCode {
			t.Errorf("%s as %q: %d %s", tt.target, tt.token, code, got)
		}
	}
}
