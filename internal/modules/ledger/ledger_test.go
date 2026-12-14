package ledger

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/migrations"
	"github.com/osugodbless/paysplit/test/fakes"
)

var start = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

type fixture struct {
	t       *testing.T
	pool    *pgxpool.Pool
	uow     *database.UnitOfWork
	ledger  *Service
	funding contracts.LedgerAccount
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	uow := database.NewUnitOfWork(pool)
	f := &fixture{t: t, pool: pool, uow: uow,
		ledger: New(Deps{DB: pool, UoW: uow, Clock: fakes.NewClock(start), IDs: uuid.NewV7}).service}
	var err error
	if f.funding, err = f.ledger.SystemAccount(t.Context(), contracts.AccountExternalFunding); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) open(kind string) contracts.LedgerAccount {
	f.t.Helper()
	a, err := f.ledger.OpenAccount(f.t.Context(), contracts.OpenAccountInput{OwnerID: uuid.Must(uuid.NewV7()), Kind: kind, Name: kind})
	if err != nil {
		f.t.Fatal(err)
	}
	return a
}

func move(ref string, from, to uuid.UUID, amount int64) contracts.PostJournal {
	return contracts.PostJournal{Reference: ref, Kind: "transfer", Entries: []contracts.PostEntry{
		{AccountID: from, Amount: -amount}, {AccountID: to, Amount: amount}}}
}

func (f *fixture) fund(to uuid.UUID, amount int64) {
	f.t.Helper()
	if _, err := f.ledger.Post(f.t.Context(), move("fund:"+uuid.NewString(), f.funding.ID, to, amount)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) balance(id uuid.UUID) int64 {
	f.t.Helper()
	a, err := f.ledger.Account(f.t.Context(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	return a.Balance
}

// checkInvariants verifies the whole ledger: every journal sums to zero,
// every balance equals the sum of its entries and its last entry's
// balance, and no user account is negative.
func (f *fixture) checkInvariants() {
	f.t.Helper()
	ctx := f.t.Context()
	var bad int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM (SELECT journal_id FROM ledger.entries GROUP BY journal_id HAVING sum(amount) <> 0) x`).Scan(&bad); err != nil || bad != 0 {
		f.t.Errorf("%d unbalanced journals (%v)", bad, err)
	}
	if err := f.pool.QueryRow(ctx, `
		SELECT count(*) FROM ledger.accounts a
		 WHERE a.balance <> COALESCE((SELECT sum(amount) FROM ledger.entries e WHERE e.account_id = a.id), 0)
		    OR a.balance <> COALESCE((SELECT balance FROM ledger.entries e WHERE e.account_id = a.id
		                              ORDER BY created_at DESC, id DESC LIMIT 1), 0)
		    OR (NOT a.allow_negative AND a.balance < 0)`).Scan(&bad); err != nil || bad != 0 {
		f.t.Errorf("%d accounts whose balance disagrees with their entries (%v)", bad, err)
	}
	var total int64
	if err := f.pool.QueryRow(ctx, `SELECT COALESCE(sum(balance), 0) FROM ledger.accounts`).Scan(&total); err != nil || total != 0 {
		f.t.Errorf("balances sum to %d, want 0 (%v)", total, err)
	}
}

func TestPostMovesMoney(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	salary, wallet := f.open("salary"), f.open("wallet")
	f.fund(salary.ID, 500_000)
	j, err := f.ledger.Post(t.Context(), contracts.PostJournal{Reference: "alloc:1", Kind: "allocation", Description: "Rent",
		Metadata: map[string]string{"rule": "r1"}, Entries: []contracts.PostEntry{{AccountID: salary.ID, Amount: -150_001}, {AccountID: wallet.ID, Amount: 150_001}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(j.Entries) != 2 || j.Metadata["rule"] != "r1" || j.ReversesID != nil {
		t.Errorf("journal: %+v", j)
	}
	if f.balance(salary.ID) != 349_999 || f.balance(wallet.ID) != 150_001 || f.balance(f.funding.ID) != -500_000 {
		t.Errorf("balances: %d %d %d", f.balance(salary.ID), f.balance(wallet.ID), f.balance(f.funding.ID))
	}
	got, err := f.ledger.Entries(t.Context(), salary.ID, nil, 10)
	if err != nil || len(got) != 2 || got[0].JournalReference != "alloc:1" || got[0].Amount != -150_001 ||
		got[0].Balance != 349_999 || got[1].Balance != 500_000 || got[0].JournalDescription != "Rent" {
		t.Errorf("entries: %+v, %v", got, err)
	}
	read, err := f.ledger.Journal(t.Context(), j.ID)
	if err != nil || read.ID != j.ID || read.Reference != "alloc:1" || len(read.Entries) != 2 || read.Metadata["rule"] != "r1" {
		t.Errorf("journal read back: %+v, %v", read, err)
	}
	for _, e := range read.Entries {
		if (e.AccountID == wallet.ID) != (e.Amount == 150_001) {
			t.Errorf("entry %+v", e)
		}
	}
	if _, err := f.ledger.Journal(t.Context(), uuid.New()); !errors.Is(err, contracts.ErrJournalNotFound) {
		t.Errorf("unknown journal: %v", err)
	}
	funded, _ := f.ledger.Entries(t.Context(), salary.ID, nil, 10)
	both, err := f.ledger.JournalEntries(t.Context(), []uuid.UUID{j.ID, funded[1].JournalID, uuid.New()})
	if err != nil || len(both) != 4 {
		t.Fatalf("entries of two journals: %+v, %v", both, err)
	}
	var sum int64
	for _, e := range both {
		sum += e.Amount
		if e.JournalID == j.ID && e.JournalReference != "alloc:1" {
			t.Errorf("entry %+v", e)
		}
	}
	if sum != 0 {
		t.Errorf("two balanced journals sum to %d", sum)
	}
	if none, err := f.ledger.JournalEntries(t.Context(), nil); err != nil || len(none) != 0 {
		t.Errorf("no journals: %+v, %v", none, err)
	}
	page, err := f.ledger.Entries(t.Context(), salary.ID, &got[0].ID, 10)
	if err != nil || len(page) != 1 || page[0].ID != got[1].ID {
		t.Errorf("second page: %+v, %v", page, err)
	}
	f.checkInvariants()
}

func TestPostIsIdempotentByReference(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b := f.open("salary"), f.open("wallet")
	f.fund(a.ID, 1000)
	first, err := f.ledger.Post(t.Context(), move("ref-1", a.ID, b.ID, 400))
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.ledger.Post(t.Context(), move("ref-1", a.ID, b.ID, 400))
	if err != nil || again.ID != first.ID || f.balance(b.ID) != 400 {
		t.Errorf("repeat: %v %v, wallet %d", again.ID, err, f.balance(b.ID))
	}
	// A repeat succeeds even after the money has moved on.
	if _, err := f.ledger.Post(t.Context(), move("spend", b.ID, a.ID, 400)); err != nil {
		t.Fatal(err)
	}
	if again, err := f.ledger.Post(t.Context(), move("ref-1", a.ID, b.ID, 400)); err != nil || again.ID != first.ID {
		t.Errorf("repeat after spending: %v", err)
	}
	for name, in := range map[string]contracts.PostJournal{
		"other amount":  move("ref-1", a.ID, b.ID, 401),
		"other account": move("ref-1", a.ID, f.open("wallet").ID, 400),
		"other kind":    {Reference: "ref-1", Kind: "allocation", Entries: move("x", a.ID, b.ID, 400).Entries},
	} {
		if _, err := f.ledger.Post(t.Context(), in); !errors.Is(err, contracts.ErrJournalConflict) {
			t.Errorf("%s: %v, want ErrJournalConflict", name, err)
		}
	}
	f.checkInvariants()
}

func TestInsufficientFundsChangesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b := f.open("salary"), f.open("wallet")
	f.fund(a.ID, 100)
	if _, err := f.ledger.Post(t.Context(), move("over", a.ID, b.ID, 101)); !errors.Is(err, contracts.ErrInsufficientFunds) {
		t.Fatalf("overdraw: %v", err)
	}
	// Inside a caller's transaction the failure leaves it usable.
	err := f.uow.Do(t.Context(), func(ctx context.Context) error {
		if _, err := f.ledger.Post(ctx, move("over-2", a.ID, b.ID, 1000)); !errors.Is(err, contracts.ErrInsufficientFunds) {
			return fmt.Errorf("want insufficient funds, got %w", err)
		}
		_, err := f.ledger.Post(ctx, move("exact", a.ID, b.ID, 100))
		return err
	})
	if err != nil || f.balance(a.ID) != 0 || f.balance(b.ID) != 100 {
		t.Errorf("after: %v, balances %d %d", err, f.balance(a.ID), f.balance(b.ID))
	}
	if _, err := f.ledger.Post(t.Context(), move("over", a.ID, b.ID, 1)); !errors.Is(err, contracts.ErrInsufficientFunds) {
		t.Errorf("a failed reference is not reserved: %v", err)
	}
	f.checkInvariants()
}

func TestPostRejectsMalformedJournals(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b, c := f.open("salary"), f.open("wallet"), f.open("wallet")
	f.fund(a.ID, 1000)
	e := func(id uuid.UUID, n int64) contracts.PostEntry { return contracts.PostEntry{AccountID: id, Amount: n} }
	tests := []struct {
		name string
		in   contracts.PostJournal
		want error
	}{
		{"unbalanced", contracts.PostJournal{Reference: "r", Kind: "k", Entries: []contracts.PostEntry{e(a.ID, -10), e(b.ID, 9)}}, errInvalidJournal},
		{"one entry", contracts.PostJournal{Reference: "r", Kind: "k", Entries: []contracts.PostEntry{e(a.ID, 0)}}, errInvalidJournal},
		{"zero amount", contracts.PostJournal{Reference: "r", Kind: "k", Entries: []contracts.PostEntry{e(a.ID, 0), e(b.ID, 0)}}, errInvalidJournal},
		{"same account twice", contracts.PostJournal{Reference: "r", Kind: "k", Entries: []contracts.PostEntry{e(a.ID, -5), e(a.ID, 5)}}, errInvalidJournal},
		{"no reference", contracts.PostJournal{Kind: "k", Entries: []contracts.PostEntry{e(a.ID, -5), e(b.ID, 5)}}, errInvalidJournal},
		{"bad kind", contracts.PostJournal{Reference: "r", Kind: "Bad Kind", Entries: []contracts.PostEntry{e(a.ID, -5), e(b.ID, 5)}}, errInvalidJournal},
		{"amount too large", contracts.PostJournal{Reference: "r", Kind: "k", Entries: []contracts.PostEntry{e(a.ID, -maxAmount-1), e(b.ID, maxAmount+1)}}, errInvalidJournal},
		{"unknown account", move("r", a.ID, uuid.Must(uuid.NewV7()), 5), contracts.ErrLedgerAccountNotFound},
		{"three-way split balances", contracts.PostJournal{Reference: "split", Kind: "k", Entries: []contracts.PostEntry{e(a.ID, -10), e(b.ID, 3), e(c.ID, 7)}}, nil},
	}
	for _, tt := range tests {
		_, err := f.ledger.Post(t.Context(), tt.in)
		if (tt.want == nil && err != nil) || (tt.want != nil && !errors.Is(err, tt.want)) {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.want)
		}
	}
	f.checkInvariants()
}

func TestReverse(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b := f.open("salary"), f.open("wallet")
	f.fund(a.ID, 1000)
	j, err := f.ledger.Post(t.Context(), move("pay", a.ID, b.ID, 600))
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.ledger.Reverse(t.Context(), j.ID, "pay:reversal", "Transfer failed")
	if err != nil || r.ReversesID == nil || *r.ReversesID != j.ID || r.Kind != "reversal" || r.Metadata["reverses_reference"] != "pay" {
		t.Fatalf("reverse: %+v, %v", r, err)
	}
	if f.balance(a.ID) != 1000 || f.balance(b.ID) != 0 {
		t.Errorf("balances after reversal: %d %d", f.balance(a.ID), f.balance(b.ID))
	}
	if again, err := f.ledger.Reverse(t.Context(), j.ID, "pay:reversal", ""); err != nil || again.ID != r.ID {
		t.Errorf("repeat reversal: %v", err)
	}
	if _, err := f.ledger.Reverse(t.Context(), j.ID, "pay:reversal-2", ""); !errors.Is(err, contracts.ErrJournalAlreadyReversed) {
		t.Errorf("second reversal: %v", err)
	}
	if _, err := f.ledger.Reverse(t.Context(), uuid.Must(uuid.NewV7()), "x", ""); !errors.Is(err, contracts.ErrJournalNotFound) {
		t.Errorf("unknown journal: %v", err)
	}
	// Money that has moved on can't be pulled back below zero.
	j2, err := f.ledger.Post(t.Context(), move("pay-2", a.ID, b.ID, 500))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ledger.Post(t.Context(), move("spend", b.ID, a.ID, 500)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ledger.Reverse(t.Context(), j2.ID, "pay-2:reversal", ""); !errors.Is(err, contracts.ErrInsufficientFunds) {
		t.Errorf("reversal into a negative balance: %v", err)
	}
	f.checkInvariants()
}

func TestLedgerRowsAreImmutable(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b := f.open("salary"), f.open("wallet")
	f.fund(a.ID, 100)
	for _, sql := range []string{
		`UPDATE ledger.entries SET amount = amount + 1`,
		`DELETE FROM ledger.entries`,
		`TRUNCATE ledger.entries CASCADE`,
		`UPDATE ledger.journals SET reference = 'x'`,
		`DELETE FROM ledger.journals`,
		`UPDATE ledger.accounts SET kind = 'other' WHERE id = '` + a.ID.String() + `'`,
		`UPDATE ledger.accounts SET allow_negative = true WHERE id = '` + b.ID.String() + `'`,
		`DELETE FROM ledger.accounts WHERE id = '` + b.ID.String() + `'`,
		`UPDATE ledger.accounts SET balance = -1 WHERE id = '` + b.ID.String() + `'`,
	} {
		if _, err := f.pool.Exec(t.Context(), sql); err == nil {
			t.Errorf("%s: allowed", sql)
		}
	}
	f.checkInvariants()
}

func TestDatabaseRefusesUnbalancedJournals(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b := f.open("salary"), f.open("wallet")
	insert := func(entries ...int64) error {
		return f.uow.Do(t.Context(), func(ctx context.Context) error {
			jid := uuid.Must(uuid.NewV7())
			if _, err := f.ledger.store.insertJournal(ctx, contracts.Journal{ID: jid, Reference: jid.String(), Kind: "k", CreatedAt: start}); err != nil {
				return err
			}
			accounts := []uuid.UUID{f.funding.ID, a.ID, b.ID}
			for i, amount := range entries {
				if _, err := database.FromContext(ctx, f.pool).Exec(ctx, `
					INSERT INTO ledger.entries (id, journal_id, account_id, amount, balance, created_at)
					VALUES ($1, $2, $3, $4, 0, $5)`, uuid.Must(uuid.NewV7()), jid, accounts[i], amount, start); err != nil {
					return err
				}
			}
			return nil
		})
	}
	for name, entries := range map[string][]int64{"unbalanced": {-5, 4}, "single": {5}, "empty": {}} {
		if err := insert(entries...); err == nil {
			t.Errorf("%s journal committed", name)
		}
	}
	if err := insert(-5, 2, 3); err != nil {
		t.Errorf("balanced journal: %v", err)
	}
}

// Random journals, many of them overdrawing, keep every invariant.
func TestRandomJournalsKeepInvariants(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	rng := rand.New(rand.NewPCG(20261212, 1)) //nolint:gosec // seeded on purpose, so failures reproduce
	accounts := []contracts.LedgerAccount{f.funding}
	for range 6 {
		accounts = append(accounts, f.open("wallet"))
	}
	var posted, refused int
	for i := range 400 {
		n := 2 + rng.IntN(3)
		perm := rng.Perm(len(accounts))[:n]
		entries := make([]contracts.PostEntry, n)
		var sum int64
		for k := range n - 1 {
			amount := rng.Int64N(200_001) - 100_000
			if amount == 0 {
				amount = 1
			}
			entries[k] = contracts.PostEntry{AccountID: accounts[perm[k]].ID, Amount: amount}
			sum += amount
		}
		if sum == 0 {
			continue
		}
		entries[n-1] = contracts.PostEntry{AccountID: accounts[perm[n-1]].ID, Amount: -sum}
		_, err := f.ledger.Post(t.Context(), contracts.PostJournal{Reference: "rand:" + strconv.Itoa(i), Kind: "random", Entries: entries})
		switch {
		case err == nil:
			posted++
		case errors.Is(err, contracts.ErrInsufficientFunds):
			refused++
		default:
			t.Fatalf("journal %d: %v", i, err)
		}
	}
	if posted < 50 || refused < 50 {
		t.Errorf("posted %d, refused %d: the generator should exercise both", posted, refused)
	}
	f.checkInvariants()
}

func TestConcurrentPosts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	accounts := make([]contracts.LedgerAccount, 4)
	for i := range accounts {
		accounts[i] = f.open("wallet")
		f.fund(accounts[i].ID, 10_000)
	}
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Go(func() {
			rng := rand.New(rand.NewPCG(uint64(w), 7)) //nolint:gosec // seeded on purpose, so failures reproduce
			for i := range 25 {
				p := rng.Perm(len(accounts))
				_, err := f.ledger.Post(context.Background(), move(fmt.Sprintf("c:%d:%d", w, i), accounts[p[0]].ID, accounts[p[1]].ID, rng.Int64N(3_000)+1))
				if err != nil && !errors.Is(err, contracts.ErrInsufficientFunds) {
					t.Error(err)
				}
			}
		})
	}
	// The same event posted from many places at once moves money once.
	ids := make(chan uuid.UUID, 10)
	for range 10 {
		wg.Go(func() {
			j, err := f.ledger.Post(context.Background(), move("same-event", f.funding.ID, accounts[0].ID, 777))
			if err != nil {
				t.Error(err)
				return
			}
			ids <- j.ID
		})
	}
	wg.Wait()
	close(ids)
	first := <-ids
	for id := range ids {
		if id != first {
			t.Errorf("same reference gave journals %s and %s", first, id)
		}
	}
	var total int64
	for _, a := range accounts {
		total += f.balance(a.ID)
	}
	if total != 40_777 {
		t.Errorf("user balances sum to %d, want 40777", total)
	}
	f.checkInvariants()
}

func TestAccounts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	again, err := f.ledger.SystemAccount(t.Context(), contracts.AccountExternalFunding)
	if err != nil || again.ID != f.funding.ID || !again.AllowNegative || again.OwnerID != nil {
		t.Errorf("system account again: %+v, %v", again, err)
	}
	var wg sync.WaitGroup
	got := make([]uuid.UUID, 8)
	for i := range got {
		wg.Go(func() {
			a, err := f.ledger.SystemAccount(context.Background(), contracts.AccountExternalPayout)
			if err != nil {
				t.Error(err)
			}
			got[i] = a.ID
		})
	}
	wg.Wait()
	for _, id := range got {
		if id != got[0] {
			t.Fatal("concurrent SystemAccount calls opened two accounts")
		}
	}
	w := f.open("wallet")
	if w.AllowNegative || w.OwnerID == nil || w.Balance != 0 || w.Currency != "NGN" {
		t.Errorf("user account: %+v", w)
	}
	for _, in := range []contracts.OpenAccountInput{
		{Kind: "wallet", Name: "x"},
		{OwnerID: uuid.Must(uuid.NewV7()), Kind: "Wallet", Name: "x"},
		{OwnerID: uuid.Must(uuid.NewV7()), Kind: "wallet"},
	} {
		if _, err := f.ledger.OpenAccount(t.Context(), in); err == nil {
			t.Errorf("OpenAccount(%+v) = nil", in)
		}
	}
	if _, err := f.ledger.Account(t.Context(), uuid.Must(uuid.NewV7())); !errors.Is(err, contracts.ErrLedgerAccountNotFound) {
		t.Errorf("unknown account: %v", err)
	}
}

func TestTotals(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	salary, wallet := f.open("salary"), f.open("wallet")
	if got, err := f.ledger.Totals(t.Context(), wallet.ID); err != nil || got != (contracts.AccountTotals{}) {
		t.Fatalf("new account: %+v, %v", got, err)
	}
	f.fund(salary.ID, 10_000)
	alloc := func(ref string, n int64) contracts.Journal {
		j, err := f.ledger.Post(t.Context(), move(ref, salary.ID, wallet.ID, n))
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	a1, _ := alloc("a1", 3000), alloc("a2", 2001)
	back, err := f.ledger.Post(t.Context(), move("back", wallet.ID, salary.ID, 999))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ledger.Reverse(t.Context(), a1.ID, "a1:rev", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ledger.Reverse(t.Context(), back.ID, "back:rev", ""); err != nil {
		t.Fatal(err)
	}
	got, err := f.ledger.Totals(t.Context(), wallet.ID)
	want := contracts.AccountTotals{Balance: 2001, In: 5001, Out: 999, ReversalIn: 999, ReversalOut: 3000}
	if err != nil || got != want {
		t.Errorf("totals = %+v, %v; want %+v", got, err, want)
	}
	if got.Balance != f.balance(wallet.ID) || got.Balance != got.In-got.Out+got.ReversalIn-got.ReversalOut {
		t.Errorf("totals disagree with the balance: %+v", got)
	}
	if _, err := f.ledger.Totals(t.Context(), uuid.Must(uuid.NewV7())); !errors.Is(err, contracts.ErrLedgerAccountNotFound) {
		t.Errorf("unknown account: %v", err)
	}
}

func TestClosureCheck(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	check := New(Deps{DB: f.pool, UoW: f.uow, Clock: fakes.NewClock(start), IDs: uuid.NewV7}).ClosureCheck()
	owner := uuid.Must(uuid.NewV7())
	open := func(kind string) contracts.LedgerAccount {
		a, err := f.ledger.OpenAccount(t.Context(), contracts.OpenAccountInput{OwnerID: owner, Kind: kind, Name: kind})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	blockers := func() []contracts.ClosureBlocker {
		t.Helper()
		got, err := check.ClosureBlockers(t.Context(), owner)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := blockers(); got != nil {
		t.Errorf("no accounts: %+v", got)
	}
	salary, wallet := open("salary"), open("wallet")
	f.fund(f.open("salary").ID, 999) // someone else's money
	if got := blockers(); got != nil {
		t.Errorf("empty accounts: %+v", got)
	}
	f.fund(salary.ID, 1_250_000)
	if _, err := f.ledger.Post(t.Context(), move("to-wallet", salary.ID, wallet.ID, 1_000_000)); err != nil {
		t.Fatal(err)
	}
	f.fund(wallet.ID, 1)
	want := []contracts.ClosureBlocker{{Code: contracts.BlockerMoneyLeft,
		Message: "₦12,500.01 is still held for you. Contact support to close an account that holds money."}}
	if got := blockers(); len(got) != 1 || got[0] != want[0] {
		t.Errorf("money held: %+v", got)
	}
	payout, err := f.ledger.SystemAccount(t.Context(), contracts.AccountExternalPayout)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ledger.Post(t.Context(), contracts.PostJournal{Reference: "out", Kind: "payout", Entries: []contracts.PostEntry{
		{AccountID: salary.ID, Amount: -250_000}, {AccountID: wallet.ID, Amount: -1_000_001}, {AccountID: payout.ID, Amount: 1_250_001}}}); err != nil {
		t.Fatal(err)
	}
	if got := blockers(); got != nil {
		t.Errorf("emptied: %+v", got)
	}
}
