package splits

import (
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

func TestPreviewRunNow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// The salary account holds less than the three incomes add up to.
	u := e.user(25_000)
	w, acct := e.wallet(u, "Rent")
	e.rule(u, "Rent", contracts.RuleToWallet, w, contracts.RuleFixed, 8_000, 1)
	e.rule(u, "Mum", contracts.RuleToBeneficiary, e.beneficiary(u, "Mum"), contracts.RulePercentage, 2_500, 2)
	first, second := e.income(u, 10_000), e.income(u, 20_000)
	done := e.income(u, 5_000)
	if _, err := e.svc.Run(t.Context(), u.id, done, TriggerAutomatic); err != nil {
		t.Fatal(err)
	}
	balance := e.ledger.balance(u.salary)

	out, err := e.svc.PreviewRunNow(t.Context(), u.id)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Incomes) != 2 || out.More || out.Incomes[0].Income.ID != first || out.Incomes[1].Income.ID != second {
		t.Fatalf("preview %+v", out)
	}
	for _, tt := range []struct {
		got                             contracts.UnsplitIncomePreview
		available, allocated, remaining int64
		amounts                         []int64
	}{
		// 10,000: rent 8,000 then 25% is 2,500 of the 2,000 left, skipped.
		{out.Incomes[0], 10_000, 8_000, 2_000, []int64{8_000, 0}},
		// 20,000 but the account holds less: rent 8,000, 25% is 5,000.
		{out.Incomes[1], min(20_000, balance), 13_000, 7_000, []int64{8_000, 5_000}},
	} {
		var amounts []int64
		for _, l := range tt.got.Lines {
			amounts = append(amounts, l.Amount)
		}
		if tt.got.Available != tt.available || tt.got.Allocated != tt.allocated || tt.got.Remaining != tt.remaining ||
			!slices.Equal(amounts, tt.amounts) || tt.got.Lines[0].Rule.Name != "Rent" {
			t.Errorf("income %d: %+v", tt.got.Income.Amount, tt.got)
		}
	}
	if out.Incomes[0].Lines[1].Outcome != contracts.AllocationSkippedInsufficientFunds {
		t.Errorf("outcome %s", out.Incomes[0].Lines[1].Outcome)
	}
	if e.count("runs") != 1 || e.ledger.balance(u.salary) != balance || e.ledger.balance(acct) != 0 {
		t.Error("a preview changed something")
	}
}

func TestPreviewRunNowLimits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(1_000_000)
	w, _ := e.wallet(u, "W")
	e.rule(u, "W", contracts.RuleToWallet, w, contracts.RuleFixed, 100, 1)
	if out, err := e.svc.PreviewRunNow(t.Context(), u.id); err != nil || len(out.Incomes) != 0 || out.Incomes == nil || out.More {
		t.Errorf("nothing waiting: %+v %v", out, err)
	}
	for range contracts.MaxRunNowIncomes + 1 {
		e.income(u, 1_000)
	}
	if out, err := e.svc.PreviewRunNow(t.Context(), u.id); err != nil || len(out.Incomes) != contracts.MaxRunNowIncomes || !out.More {
		t.Errorf("too many: %d incomes, more %v, %v", len(out.Incomes), out.More, err)
	}

	unverified := e.user(1_000)
	e.income(unverified, 500)
	e.kyc.approved[unverified.id] = false
	noRules := e.user(1_000)
	e.income(noRules, 500)
	for _, tt := range []struct {
		name string
		user user
		want error
	}{{"not verified", unverified, contracts.ErrKYCRequired}, {"no active rules", noRules, contracts.ErrNoActiveRules}} {
		if _, err := e.svc.PreviewRunNow(t.Context(), tt.user.id); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
}

func TestRunNowOneIncome(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(30_000)
	w, acct := e.wallet(u, "Rent")
	e.rule(u, "Rent", contracts.RuleToWallet, w, contracts.RuleFixed, 3_000, 1)
	e.rule(u, "Mum", contracts.RuleToBeneficiary, e.beneficiary(u, "Mum"), contracts.RuleFixed, 1_000, 2)
	e.rule(u, "Big", contracts.RuleToWallet, w, contracts.RuleFixed, 50_000, 3)
	older, picked := e.income(u, 10_000), e.income(u, 10_000)

	out, err := e.svc.RunNow(t.Context(), u.id, contracts.RunNowRequest{IncomeID: &picked})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Runs) != 1 || !out.More {
		t.Fatalf("run now %+v", out)
	}
	r := out.Runs[0]
	if r.IncomeID != picked || r.Trigger != "manual" || r.Status != "pending" || r.ToWallets != 3_000 || r.ToBeneficiaries != 1_000 ||
		r.Remainder != 6_000 || r.Counts != (contracts.SplitItemCounts{Successful: 1, Pending: 1, Skipped: 1}) || len(r.Items) != 3 ||
		*r.Items[2].SkipReason != "insufficient_funds" || r.Items[1].DestinationName != "Mum" {
		t.Errorf("run %+v", r)
	}
	if !e.incomes.split(picked) || e.incomes.split(older) || e.ledger.balance(acct) != 3_000 || len(e.payouts.queued()) != 1 {
		t.Error("only the picked income should be split")
	}
	ev := e.auditor.Events()
	if len(ev) != 1 || ev[0].ActorType != contracts.ActorUser || ev[0].ActorID != u.id || ev[0].Metadata["trigger"] != "manual" {
		t.Errorf("audit %+v", ev)
	}
	if got := e.stored(picked); got == nil || got.Trigger != TriggerManual {
		t.Errorf("stored %+v", got)
	}
}

func TestRunNowAll(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(15_000)
	w, acct := e.wallet(u, "Rent")
	e.rule(u, "Rent", contracts.RuleToWallet, w, contracts.RulePercentage, 5_000, 1)
	ins := []uuid.UUID{e.income(u, 10_000), e.income(u, 10_000), e.income(u, 10_000)}

	out, err := e.svc.RunNow(t.Context(), u.id, contracts.RunNowRequest{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Runs) != 3 || out.More {
		t.Fatalf("run now %+v", out)
	}
	// Each takes half of its own income from what the ones before it left:
	// 15,000, then 10,000, then 5,000.
	for i, want := range []int64{5_000, 5_000, 5_000} {
		r := out.Runs[i]
		if r.IncomeID != ins[i] || r.ToWallets != want || r.Trigger != "manual" || !e.incomes.split(ins[i]) {
			t.Errorf("run %d: %+v", i, r)
		}
	}
	if e.ledger.balance(acct) != 15_000 || e.ledger.balance(u.salary) != 0 || e.count("runs") != 3 {
		t.Errorf("wallet %d, salary %d, %d runs", e.ledger.balance(acct), e.ledger.balance(u.salary), e.count("runs"))
	}

	// Leftovers are never split again.
	if _, err := e.svc.RunNow(t.Context(), u.id, contracts.RunNowRequest{All: true}); !errors.Is(err, contracts.ErrNothingToSplit) {
		t.Errorf("again: %v", err)
	}
	if _, err := e.svc.RunNow(t.Context(), u.id, contracts.RunNowRequest{IncomeID: &ins[0]}); !errors.Is(err, contracts.ErrIncomeAlreadySplit) {
		t.Errorf("one again: %v", err)
	}
	if e.count("runs") != 3 {
		t.Errorf("%d runs", e.count("runs"))
	}
}

func TestRunNowAllIsCappedAndAtomic(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(1_000_000)
	w, _ := e.wallet(u, "W")
	e.rule(u, "W", contracts.RuleToWallet, w, contracts.RuleFixed, 100, 1)
	for range contracts.MaxRunNowIncomes + 2 {
		e.income(u, 1_000)
	}
	out, err := e.svc.RunNow(t.Context(), u.id, contracts.RunNowRequest{All: true})
	if err != nil || len(out.Runs) != contracts.MaxRunNowIncomes || !out.More {
		t.Fatalf("%d runs, more %v, %v", len(out.Runs), out.More, err)
	}

	// A run that fails partway leaves none of the others behind: the second
	// income's salary account can't be read.
	v := e.user(1_000_000)
	vw, _ := e.wallet(v, "W")
	e.rule(v, "W", contracts.RuleToWallet, vw, contracts.RuleFixed, 100, 1)
	e.income(v, 1_000)
	broken := e.income(v, 1_000)
	e.incomes.mu.Lock()
	in := e.incomes.by[broken]
	in.SalaryLedgerAccountID = uuid.Must(uuid.NewV7())
	e.incomes.by[broken] = in
	e.incomes.mu.Unlock()
	before := e.count("runs")
	if _, err := e.svc.RunNow(t.Context(), v.id, contracts.RunNowRequest{All: true}); err == nil {
		t.Fatal("Run Now succeeded with an unreadable salary account")
	}
	if e.count("runs") != before {
		t.Errorf("%d runs kept of a failed Run Now", e.count("runs")-before)
	}
}

func TestRunNowRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(1_000)
	w, _ := e.wallet(u, "W")
	e.rule(u, "W", contracts.RuleToWallet, w, contracts.RuleFixed, 100, 1)
	in := e.income(u, 500)
	other := e.user(1_000)
	theirs := e.income(other, 500)
	unverified := e.user(1_000)
	e.income(unverified, 500)
	e.kyc.approved[unverified.id] = false
	noRules := e.user(1_000)
	e.income(noRules, 500)
	empty := e.user(1_000)
	unknown := uuid.Must(uuid.NewV7())

	for _, tt := range []struct {
		name string
		user user
		req  contracts.RunNowRequest
		want error
	}{
		{"neither", u, contracts.RunNowRequest{}, nil},
		{"both", u, contracts.RunNowRequest{IncomeID: &in, All: true}, nil},
		{"someone else's income", u, contracts.RunNowRequest{IncomeID: &theirs}, contracts.ErrSalaryIncomeNotFound},
		{"unknown income", u, contracts.RunNowRequest{IncomeID: &unknown}, contracts.ErrSalaryIncomeNotFound},
		{"not verified", unverified, contracts.RunNowRequest{All: true}, contracts.ErrKYCRequired},
		{"no active rules", noRules, contracts.RunNowRequest{All: true}, contracts.ErrNoActiveRules},
		{"nothing waiting", empty, contracts.RunNowRequest{All: true}, contracts.ErrNothingToSplit},
	} {
		_, err := e.svc.RunNow(t.Context(), tt.user.id, tt.req)
		if tt.want == nil {
			if invalid := (*validator.Validator)(nil); !errors.As(err, &invalid) {
				t.Errorf("%s: %v, want a validation error", tt.name, err)
			}
			continue
		}
		if !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.want)
		}
	}
	if e.count("runs") != 0 || e.ledger.count() != 0 {
		t.Error("a refused Run Now left something behind")
	}
}

// Presses racing on the same incomes split each once.
func TestRunNowRaces(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(100_000)
	w, acct := e.wallet(u, "W")
	e.rule(u, "W", contracts.RuleToWallet, w, contracts.RuleFixed, 1_000, 1)
	in := e.income(u, 10_000)
	e.income(u, 10_000)
	var wg sync.WaitGroup
	errs := make([]error, 6)
	for i := range errs {
		wg.Go(func() {
			req := contracts.RunNowRequest{All: true}
			if i%2 == 0 {
				req = contracts.RunNowRequest{IncomeID: &in}
			}
			_, errs[i] = e.svc.RunNow(t.Context(), u.id, req)
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil && !errors.Is(err, contracts.ErrIncomeAlreadySplit) && !errors.Is(err, contracts.ErrNothingToSplit) {
			t.Errorf("press %d: %v", i, err)
		}
	}
	if e.count("runs") != 2 || e.ledger.balance(acct) != 2_000 {
		t.Errorf("%d runs, wallet %d", e.count("runs"), e.ledger.balance(acct))
	}
}
