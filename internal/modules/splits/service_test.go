package splits

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/modules/splits/engine"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/migrations"
	"github.com/osugodbless/paysplit/test/fakes"
)

var start = time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)

type env struct {
	t       *testing.T
	pool    *pgxpool.Pool
	svc     *Service
	ledger  *ledger
	incomes *incomes
	rules   *rules
	dests   *destinations
	kyc     *kyc
	payouts *payouts
	auditor *fakes.Auditor
	clock   *fakes.Clock
	notes   *notices
	history *fakes.History
	logs    *syncBuffer
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	e := &env{t: t, pool: pool, ledger: &ledger{accounts: map[uuid.UUID]*contracts.LedgerAccount{}, journals: map[string]contracts.Journal{}},
		incomes: &incomes{by: map[uuid.UUID]contracts.SplitIncome{}}, rules: &rules{by: map[uuid.UUID][]contracts.RuleResponse{}},
		dests: &destinations{wallets: map[uuid.UUID]contracts.Wallet{}, benefs: map[uuid.UUID]contracts.Beneficiary{}},
		kyc:   &kyc{approved: map[uuid.UUID]bool{}}, payouts: &payouts{}, auditor: &fakes.Auditor{}, clock: fakes.NewClock(start), notes: &notices{}, history: &fakes.History{}, logs: &syncBuffer{}}
	m := New(Deps{DB: pool, UoW: database.NewUnitOfWork(pool), Ledger: e.ledger, Incomes: e.incomes, Rules: e.rules,
		Wallets: e.dests, Beneficiaries: beneficiaries{e.dests}, Payouts: e.payouts, PayoutStatuses: e.payouts, Notifier: e.notes, History: e.history, Eligibility: e.kyc, Allocate: engine.Allocate,
		Auditor: e.auditor, Clock: e.clock, IDs: uuid.NewV7, Log: slog.New(slog.NewTextHandler(e.logs, nil))})
	e.svc = m.service
	return e
}

// user is an approved user with a salary ledger account holding balance.
type user struct {
	id     uuid.UUID
	salary uuid.UUID
}

func (e *env) user(balance int64) user {
	u := uuid.Must(uuid.NewV7())
	e.kyc.mu.Lock()
	e.kyc.approved[u] = true
	e.kyc.mu.Unlock()
	return user{id: u, salary: e.ledger.open(u, "salary", balance)}
}

func (e *env) income(u user, amount int64) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	e.incomes.mu.Lock()
	e.incomes.by[id] = contracts.SplitIncome{SalaryLedgerAccountID: u.salary,
		Income: contracts.SalaryIncome{ID: id, UserID: u.id, Amount: amount, Reference: "ref-" + id.String()}}
	e.incomes.mu.Unlock()
	return id
}

// wallet adds a wallet and returns its id and ledger account.
func (e *env) wallet(u user, name string) (uuid.UUID, uuid.UUID) {
	id, acct := uuid.Must(uuid.NewV7()), e.ledger.open(u.id, "wallet", 0)
	e.dests.mu.Lock()
	e.dests.wallets[id] = contracts.Wallet{ID: id, UserID: u.id, Name: name, Category: "savings", LedgerAccountID: acct}
	e.dests.mu.Unlock()
	return id, acct
}

func (e *env) beneficiary(u user, name string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	e.dests.mu.Lock()
	e.dests.benefs[id] = contracts.Beneficiary{ID: id, UserID: u.id, Name: name, Category: "family", RecipientCode: "RCP_" + name}
	e.dests.mu.Unlock()
	return id
}

// rule adds an active rule; amount is kobo for fixed, basis points for
// percentage. Rules run in the order they are added.
func (e *env) rule(u user, name string, t contracts.RuleDestinationType, dest uuid.UUID, m contracts.RuleMethod, v int64, priority int) uuid.UUID {
	r := contracts.RuleResponse{ID: uuid.Must(uuid.NewV7()), Name: name, Destination: contracts.RuleDestination{Type: t, ID: dest},
		Method: m, Priority: priority, Status: contracts.RuleActive}
	if m == contracts.RuleFixed {
		r.Amount = &v
	} else {
		bps := int(v)
		r.BasisPoints = &bps
	}
	e.rules.mu.Lock()
	e.rules.by[u.id] = append(e.rules.by[u.id], r)
	e.rules.mu.Unlock()
	return r.ID
}

func (e *env) stored(incomeID uuid.UUID) *Run {
	e.t.Helper()
	r, err := e.svc.store.runByIncome(e.t.Context(), incomeID)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) count(table string) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(e.t.Context(), `SELECT count(*) FROM splits.`+table).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestRunSplitsAnIncome(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// ₦500,000.01 arrives; ₦100.00 of older salary is already there.
	u := e.user(50_000_001 + 10_000)
	in := e.income(u, 50_000_001)
	mum := e.beneficiary(u, "Mum")
	rent, rentAcct := e.wallet(u, "Rent")
	travel, travelAcct := e.wallet(u, "Travel")
	fun, funAcct := e.wallet(u, "Fun")
	mumRule := e.rule(u, "Mum", contracts.RuleToBeneficiary, mum, contracts.RulePercentage, 1000, 1)
	e.rule(u, "Rent", contracts.RuleToWallet, rent, contracts.RuleFixed, 30_000_000, 2)
	e.rule(u, "Travel", contracts.RuleToWallet, travel, contracts.RulePercentage, 2000, 3)
	e.rule(u, "Fun", contracts.RuleToWallet, fun, contracts.RuleFixed, 10_000_000, 4)

	r, err := e.svc.Run(t.Context(), u.id, in, TriggerAutomatic)
	if err != nil {
		t.Fatal(err)
	}
	// 10% and 20% of 50,000,001 round down to 5,000,000 and 10,000,000;
	// Fun's 10,000,000 doesn't fit in the 5,000,001 left and is skipped.
	want := []struct {
		name      string
		requested int64
		available int64
		actual    int64
		status    ItemStatus
		skip      SkipReason
	}{
		{"Mum", 5_000_000, 50_000_001, 5_000_000, ItemPending, ""},
		{"Rent", 30_000_000, 45_000_001, 30_000_000, ItemSuccessful, ""},
		{"Travel", 10_000_000, 15_000_001, 10_000_000, ItemSuccessful, ""},
		{"Fun", 10_000_000, 5_000_001, 0, ItemSkipped, SkipInsufficientFunds},
	}
	if len(r.Items) != len(want) {
		t.Fatalf("%d items", len(r.Items))
	}
	for i, w := range want {
		it := r.Items[i]
		var skip SkipReason
		if it.SkipReason != nil {
			skip = *it.SkipReason
		}
		if it.RuleName != w.name || it.DestinationName != w.name || it.Requested != w.requested || it.Available != w.available ||
			it.Actual != w.actual || it.Status != w.status || skip != w.skip || it.Position != i+1 {
			t.Errorf("item %d: %+v", i, it)
		}
	}
	if r.Base != 50_000_001 || r.Available != 50_000_001 || r.ToWallets != 40_000_000 || r.ToBeneficiaries != 5_000_000 ||
		r.Remainder != 5_000_001 || r.Status != RunPending || r.Trigger != TriggerAutomatic || r.JournalID == nil {
		t.Errorf("run %+v", r)
	}

	hold, _ := e.svc.store.holdAccount(t.Context(), u.id)
	for name, c := range map[string]struct {
		acct uuid.UUID
		want int64
	}{
		"salary": {u.salary, 5_000_001 + 10_000}, "rent": {rentAcct, 30_000_000}, "travel": {travelAcct, 10_000_000},
		"fun": {funAcct, 0}, "hold": {hold, 5_000_000},
	} {
		if got := e.ledger.balance(c.acct); got != c.want {
			t.Errorf("%s balance %d, want %d", name, got, c.want)
		}
	}
	j := e.ledger.journals["split:"+in.String()]
	if j.ID != *r.JournalID || j.Kind != "split_allocation" || len(j.Entries) != 4 || j.Metadata["run_id"] != r.ID.String() {
		t.Errorf("journal %+v", j)
	}
	if !e.incomes.split(in) {
		t.Error("income not marked split")
	}

	got := e.stored(in)
	if got == nil || got.ID != r.ID || got.Status != RunPending || got.Remainder != 5_000_001 || len(got.Items) != 4 ||
		got.Items[0].RuleID != mumRule || got.Items[0].Method != contracts.RulePercentage || *got.Items[0].BasisPoints != 1000 ||
		got.Items[1].Amount == nil || *got.Items[1].Amount != 30_000_000 || got.Items[3].Priority != 4 {
		t.Errorf("stored %+v", got)
	}
	// Only the wallets paid are recorded here; Mum's transfer records itself.
	h := e.history.Entries()
	if len(h) != 2 {
		t.Fatalf("history %+v", h)
	}
	for i, w := range []struct {
		item   Item
		dest   uuid.UUID
		amount int64
		acct   uuid.UUID
	}{{r.Items[1], rent, 30_000_000, rentAcct}, {r.Items[2], travel, 10_000_000, travelAcct}} {
		x := h[i]
		if *x.SplitRunID != r.ID || x.RuleName != w.item.RuleName || *x.JournalID != *r.JournalID || *x.LedgerAccountID != w.acct {
			t.Errorf("history %d settlement: %+v", i, x)
		}
		if x.UserID != u.id || x.Source != contracts.SourceSplitItem || x.SourceID != w.item.ID ||
			x.Type != contracts.TransactionWalletAllocation || x.Status != contracts.TransactionSuccessful || x.Amount != w.amount ||
			x.Reference != w.item.ID.String() || x.Category != "savings" || x.DestinationType != contracts.DestinationWallet ||
			*x.DestinationID != w.dest || x.DestinationName != w.item.DestinationName || !x.OccurredAt.Equal(r.CreatedAt) ||
			x.Description != "Split to "+w.item.DestinationName+" by rule "+w.item.RuleName {
			t.Errorf("history %d: %+v", i, x)
		}
	}
	events := e.auditor.Events()
	if len(events) != 1 || events[0].Action != "split.executed" || events[0].EntityID != r.ID ||
		events[0].ActorType != contracts.ActorSystem || events[0].Metadata["remainder"] != "5000001" {
		t.Errorf("audit %+v", events)
	}
}

func TestRunStatus(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tests := []struct {
		name    string
		fixed   []int64
		benef   bool
		want    RunStatus
		journal bool
	}{
		{"every wallet paid", []int64{100, 200}, false, RunSuccessful, true},
		{"one wallet skipped", []int64{900, 200}, false, RunPartiallyCompleted, true},
		{"nothing fits", []int64{1001, 2000}, false, RunFailed, false},
		{"a transfer waiting", []int64{100}, true, RunPending, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			u := e.user(1000)
			in := e.income(u, 1000)
			for i, amount := range tc.fixed {
				w, _ := e.wallet(u, "W")
				e.rule(u, "W", contracts.RuleToWallet, w, contracts.RuleFixed, amount, i+1)
			}
			if tc.benef {
				e.rule(u, "B", contracts.RuleToBeneficiary, e.beneficiary(u, "B"), contracts.RuleFixed, 50, 9)
			}
			r, err := e.svc.Run(t.Context(), u.id, in, TriggerAutomatic)
			if err != nil {
				t.Fatal(err)
			}
			if r.Status != tc.want || (r.JournalID != nil) != tc.journal || !e.incomes.split(in) {
				t.Errorf("run %+v", r)
			}
			if r.ToWallets+r.ToBeneficiaries+r.Remainder != r.Base {
				t.Errorf("parts %d+%d+%d don't add up to %d", r.ToWallets, r.ToBeneficiaries, r.Remainder, r.Base)
			}
			if got := e.stored(in); got == nil || got.Status != tc.want {
				t.Errorf("stored %+v", got)
			}
		})
	}
}

// A run spends this income only: neither older salary nor money that has
// since left the account.
func TestRunSpendsOnlyThisIncome(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tests := []struct {
		name      string
		balance   int64
		available int64
		remainder int64
	}{
		// 3,000 of older salary sits beside the new 5,000: the 6,000 rule
		// is skipped, and 50% is of the 5,000.
		{"older salary is left alone", 8_000, 5_000, 2_500},
		// Only 2,000 of the income is still there: 50% (2,500) doesn't fit.
		{"never more than the account holds", 2_000, 2_000, 5_000},
		{"an empty account", 0, 0, 5_000},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			u := e.user(tc.balance)
			in := e.income(u, 5_000)
			big, _ := e.wallet(u, "Big")
			half, halfAcct := e.wallet(u, "Half")
			e.rule(u, "Big", contracts.RuleToWallet, big, contracts.RuleFixed, 6_000, 1)
			e.rule(u, "Half", contracts.RuleToWallet, half, contracts.RulePercentage, 5000, 2)
			r, err := e.svc.Run(t.Context(), u.id, in, TriggerAutomatic)
			if err != nil {
				t.Fatal(err)
			}
			if r.Available != tc.available || r.Remainder != tc.remainder || r.Items[0].Status != ItemSkipped {
				t.Errorf("run %+v", r)
			}
			if got := e.ledger.balance(u.salary) + e.ledger.balance(halfAcct); got != tc.balance {
				t.Errorf("money made or lost: %d, want %d", got, tc.balance)
			}
		})
	}
}

func TestRunRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(1000)
	w, _ := e.wallet(u, "W")
	e.rule(u, "W", contracts.RuleToWallet, w, contracts.RuleFixed, 100, 1)
	unverified := e.user(1000)
	noRules := e.user(1000)
	split := e.income(u, 500)
	e.incomes.by[split] = contracts.SplitIncome{Split: true, SalaryLedgerAccountID: u.salary, Income: contracts.SalaryIncome{ID: split, UserID: u.id, Amount: 500}}
	e.kyc.approved[unverified.id] = false

	tests := []struct {
		name   string
		user   user
		income uuid.UUID
		want   error
	}{
		{"not verified", unverified, e.income(unverified, 500), contracts.ErrKYCRequired},
		{"no active rules", noRules, e.income(noRules, 500), contracts.ErrNoActiveRules},
		{"someone else's income", noRules, e.income(u, 500), contracts.ErrSalaryIncomeNotFound},
		{"unknown income", u, uuid.Must(uuid.NewV7()), contracts.ErrSalaryIncomeNotFound},
		{"already split", u, split, contracts.ErrIncomeAlreadySplit},
	}
	for _, tc := range tests {
		if _, err := e.svc.Run(t.Context(), tc.user.id, tc.income, TriggerAutomatic); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	if e.count("runs") != 0 || e.ledger.count() != 0 || e.ledger.balance(u.salary) != 1000 || len(e.auditor.Events()) != 0 {
		t.Error("a refused run left something behind")
	}

	// Another user can't read a run by its income either.
	in := e.income(u, 500)
	if _, err := e.svc.Run(t.Context(), u.id, in, TriggerAutomatic); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Run(t.Context(), noRules.id, in, TriggerAutomatic); !errors.Is(err, contracts.ErrSalaryIncomeNotFound) {
		t.Errorf("someone else's run: %v", err)
	}
}

// However often an income is run, and however many runs race, it is split
// once and every caller gets that run.
func TestAnIncomeSplitsOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(10_000)
	in := e.income(u, 10_000)
	w, acct := e.wallet(u, "W")
	e.rule(u, "W", contracts.RuleToWallet, w, contracts.RuleFixed, 3_000, 1)
	e.rule(u, "B", contracts.RuleToBeneficiary, e.beneficiary(u, "B"), contracts.RuleFixed, 1_000, 2)
	e.rules.delay = 30 * time.Millisecond

	var wg sync.WaitGroup
	runs := make([]Run, 8)
	errs := make([]error, len(runs))
	for i := range runs {
		wg.Go(func() { runs[i], errs[i] = e.svc.Run(t.Context(), u.id, in, TriggerAutomatic) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	if again, err := e.svc.Run(t.Context(), u.id, in, TriggerAutomatic); err != nil || again.ID != runs[0].ID {
		t.Errorf("run again: %+v %v", again.ID, err)
	}
	if _, err := e.svc.Run(t.Context(), u.id, in, TriggerManual); !errors.Is(err, contracts.ErrIncomeAlreadySplit) {
		t.Errorf("run again by hand: %v", err)
	}
	for i, r := range runs {
		if r.ID != runs[0].ID || len(r.Items) != 2 {
			t.Errorf("caller %d got run %s with %d items", i, r.ID, len(r.Items))
		}
	}
	if e.count("runs") != 1 || e.count("run_items") != 2 || e.count("payout_holds") != 1 || e.ledger.count() != 1 ||
		len(e.auditor.Events()) != 1 {
		t.Errorf("%d runs, %d items, %d holds, %d journals, %d audits", e.count("runs"), e.count("run_items"),
			e.count("payout_holds"), e.ledger.count(), len(e.auditor.Events()))
	}
	if e.ledger.balance(u.salary) != 6_000 || e.ledger.balance(acct) != 3_000 {
		t.Errorf("salary %d, wallet %d", e.ledger.balance(u.salary), e.ledger.balance(acct))
	}
}

func TestPayoutHoldOpenedOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(2_000)
	e.rule(u, "B", contracts.RuleToBeneficiary, e.beneficiary(u, "B"), contracts.RuleFixed, 400, 1)
	for range 2 {
		if _, err := e.svc.Run(t.Context(), u.id, e.income(u, 1_000), TriggerAutomatic); err != nil {
			t.Fatal(err)
		}
	}
	hold, _ := e.svc.store.holdAccount(t.Context(), u.id)
	if e.count("payout_holds") != 1 || e.ledger.balance(hold) != 800 || e.ledger.balance(u.salary) != 1_200 {
		t.Errorf("%d holds, hold %d, salary %d", e.count("payout_holds"), e.ledger.balance(hold), e.ledger.balance(u.salary))
	}
	if a, _ := e.ledger.Account(t.Context(), hold); a.Kind != "payout_hold" || a.OwnerID == nil || *a.OwnerID != u.id {
		t.Errorf("hold account %+v", a)
	}
}

func TestIncomesSplitAsTheyArrive(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(1_000)
	w, acct := e.wallet(u, "W")
	e.rule(u, "W", contracts.RuleToWallet, w, contracts.RuleFixed, 250, 1)
	in := e.income(u, 1_000)
	e.svc.OnIncomeReceived(t.Context(), e.incomes.by[in].Income)
	if !e.incomes.split(in) || e.ledger.balance(acct) != 250 {
		t.Error("the new income was not split")
	}

	// Without verification or an active rule the income waits, unsplit.
	unverified := e.user(1_000)
	e.kyc.approved[unverified.id] = false
	noRules := e.user(1_000)
	for _, x := range []user{unverified, noRules} {
		in := e.income(x, 1_000)
		e.svc.OnIncomeReceived(t.Context(), e.incomes.by[in].Income)
		if e.incomes.split(in) || e.ledger.balance(x.salary) != 1_000 {
			t.Error("an ineligible income was split")
		}
	}
	logs := e.logs.String()
	for _, want := range []string{"reason=kyc_required", "reason=no_active_rules", "msg=\"salary income split\""} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %q:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, "level=ERROR") {
		t.Errorf("logged an error:\n%s", logs)
	}
}
