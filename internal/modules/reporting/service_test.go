package reporting

import (
	"context"
	"errors"
	"slices"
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

var start = time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)

type env struct {
	t      *testing.T
	pool   *pgxpool.Pool
	m      *Module
	svc    *Service
	clock  *fakes.Clock
	ledger *journals
	src    *fakeSources
}

// journals is a ledger that only reads the journals put in it.
type journals struct {
	contracts.Ledger
	by map[uuid.UUID]contracts.Journal
}

func (j *journals) Journal(_ context.Context, id uuid.UUID) (contracts.Journal, error) {
	got, ok := j.by[id]
	if !ok {
		return contracts.Journal{}, contracts.ErrJournalNotFound
	}
	return got, nil
}

func (j *journals) JournalEntries(_ context.Context, ids []uuid.UUID) ([]contracts.LedgerEntry, error) {
	var out []contracts.LedgerEntry
	for _, id := range ids {
		for _, e := range j.by[id].Entries {
			e.JournalID = id
			out = append(out, e)
		}
	}
	return out, nil
}

// journal adds a journal crediting amount to account and returns the
// settlement naming it.
func (e *env) journal(account uuid.UUID, amount int64) contracts.Settlement {
	id, from := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	e.ledger.by[id] = contracts.Journal{ID: id, Entries: []contracts.LedgerEntry{
		{AccountID: from, Amount: -amount}, {AccountID: account, Amount: amount}}}
	return contracts.Settlement{JournalID: &id, LedgerAccountID: &account}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	e := &env{t: t, pool: pool, clock: fakes.NewClock(start), ledger: &journals{by: map[uuid.UUID]contracts.Journal{}}}
	e.src = newSources(pool)
	e.m = New(Deps{DB: pool, Ledger: e.ledger, UoW: database.NewUnitOfWork(pool), Clock: e.clock, IDs: uuid.NewV7})
	e.m.SetSources(e.src.all())
	e.svc = e.m.service
	return e
}

func ptr[T any](v T) *T { return &v }

// salary is a salary income entry occurring at.
func salary(user uuid.UUID, amount int64, ref string, at time.Time) contracts.HistoryEntry {
	return contracts.HistoryEntry{UserID: user, Source: contracts.SourceSalaryIncome, SourceID: uuid.Must(uuid.NewV7()),
		Type: contracts.TransactionSalaryReceived, Status: contracts.TransactionSuccessful, Amount: amount, Reference: ref,
		Description: "Salary received", SourceName: "Salary pay-in", DestinationType: contracts.DestinationSalaryAccount,
		DestinationName: "Salary account", OccurredAt: at}
}

// payout is a beneficiary transfer entry to dest occurring at.
func payout(user, dest uuid.UUID, name string, amount int64, at time.Time) contracts.HistoryEntry {
	id := uuid.Must(uuid.NewV7())
	return contracts.HistoryEntry{UserID: user, Source: contracts.SourceSplitItem, SourceID: id,
		Type: contracts.TransactionBeneficiaryTransfer, Status: contracts.TransactionPending, Amount: amount,
		Reference: id.String(), Description: "Transfer to " + name, Category: "family", SourceName: "Salary account",
		DestinationType: contracts.DestinationBeneficiary, DestinationID: &dest, DestinationName: name, OccurredAt: at}
}

func (e *env) record(entries ...contracts.HistoryEntry) {
	e.t.Helper()
	for _, x := range entries {
		if err := e.svc.Record(e.t.Context(), x); err != nil {
			e.t.Fatal(err)
		}
	}
}

func (e *env) list(user uuid.UUID, f contracts.TransactionFilter) contracts.TransactionListResponse {
	e.t.Helper()
	out, err := e.svc.List(e.t.Context(), user, f)
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *env) count() int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(e.t.Context(), `SELECT count(*) FROM reporting.transactions`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func refs(out contracts.TransactionListResponse) []string {
	var r []string
	for _, x := range out.Transactions {
		r = append(r, x.Reference)
	}
	return r
}

func TestRecordOncePerSource(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	s := salary(u, 50_000_000, "T-1", start)
	e.record(s)
	again := s
	again.Amount, again.Reference = 1, "T-other"
	e.record(again)
	if n := e.count(); n != 1 {
		t.Fatalf("%d rows after a repeat", n)
	}
	got := e.list(u, contracts.TransactionFilter{}).Transactions
	if len(got) != 1 || got[0].Amount != 50_000_000 || got[0].Reference != "T-1" || got[0].Category != nil ||
		got[0].DestinationID != nil || got[0].Source != "Salary pay-in" || got[0].Destination != "Salary account" {
		t.Errorf("row %+v", got)
	}
}

func TestRecordRejects(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, w := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	tests := []struct {
		name   string
		change func(*contracts.HistoryEntry)
	}{
		{"zero amount", func(x *contracts.HistoryEntry) { x.Amount = 0 }},
		{"negative amount", func(x *contracts.HistoryEntry) { x.Amount = -1 }},
		{"no user", func(x *contracts.HistoryEntry) { x.UserID = uuid.Nil }},
		{"no reference", func(x *contracts.HistoryEntry) { x.Reference = "" }},
		{"unknown type", func(x *contracts.HistoryEntry) { x.Type = "fee" }},
		{"unknown status", func(x *contracts.HistoryEntry) { x.Status = "done" }},
		{"salary account with an id", func(x *contracts.HistoryEntry) { x.DestinationID = &w }},
		{"wallet without an id", func(x *contracts.HistoryEntry) { x.DestinationType = contracts.DestinationWallet }},
		{"no time", func(x *contracts.HistoryEntry) { x.OccurredAt = time.Time{} }},
	}
	for _, tt := range tests {
		x := salary(u, 100, "T", start)
		tt.change(&x)
		if err := e.svc.Record(t.Context(), x); !errors.Is(err, contracts.ErrInvalidInput) {
			t.Errorf("%s: err = %v", tt.name, err)
		}
	}
	if n := e.count(); n != 0 {
		t.Errorf("%d rows stored", n)
	}
}

func TestProgressOnlyMovesForward(t *testing.T) {
	t.Parallel()
	S, P, R, F, V := contracts.TransactionSuccessful, contracts.TransactionPending, contracts.TransactionRetrying,
		contracts.TransactionFailed, contracts.TransactionReversed
	tests := []struct {
		steps []contracts.TransactionStatus
		want  contracts.TransactionStatus
	}{
		{[]contracts.TransactionStatus{S}, S},
		{[]contracts.TransactionStatus{R, R, S}, S},
		{[]contracts.TransactionStatus{S, V}, V},
		{[]contracts.TransactionStatus{S, F}, S},
		{[]contracts.TransactionStatus{S, P}, S},
		{[]contracts.TransactionStatus{S, R}, S},
		{[]contracts.TransactionStatus{F, S}, F},
		{[]contracts.TransactionStatus{V, S}, V},
		{[]contracts.TransactionStatus{R, F, R}, F},
	}
	e := newEnv(t)
	u, b := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	for _, tt := range tests {
		x := payout(u, b, "Mum", 2_000_000, start)
		e.record(x)
		for _, st := range tt.steps {
			if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: x.Source, SourceID: x.SourceID, Status: st}); err != nil {
				t.Fatal(err)
			}
		}
		var got contracts.TransactionStatus
		if err := e.pool.QueryRow(t.Context(), `SELECT status FROM reporting.transactions WHERE source_id = $1`,
			x.SourceID).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != tt.want {
			t.Errorf("%v: %s, want %s", tt.steps, got, tt.want)
		}
	}
	if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: contracts.SourceSplitItem, SourceID: uuid.Must(uuid.NewV7()), Status: S}); err != nil {
		t.Errorf("a source with no row: %v", err)
	}
	if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: contracts.SourceSplitItem, SourceID: uuid.Must(uuid.NewV7()), Status: "done"}); !errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("unknown status: %v", err)
	}
}

func TestProgressKeepsTheLatestReference(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, b := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	x := payout(u, b, "Mum", 2_000_000, start)
	e.record(x)
	e.clock.Advance(time.Minute)
	if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: x.Source, SourceID: x.SourceID, Status: contracts.TransactionRetrying, Reference: "attempt-2"}); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Minute)
	if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: x.Source, SourceID: x.SourceID, Status: contracts.TransactionSuccessful}); err != nil {
		t.Fatal(err)
	}
	got := e.list(u, contracts.TransactionFilter{}).Transactions[0]
	if got.Reference != "attempt-2" || got.Status != contracts.TransactionSuccessful ||
		!got.UpdatedAt.Equal(start.Add(2*time.Minute)) || !got.OccurredAt.Equal(start) {
		t.Errorf("row %+v", got)
	}
}

// Rows recorded inside a unit of work go with it.
func TestRecordJoinsTheUnitOfWork(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	boom := errors.New("boom")
	err := database.NewUnitOfWork(e.pool).Do(t.Context(), func(ctx context.Context) error {
		if err := e.svc.Record(ctx, salary(uuid.Must(uuid.NewV7()), 100, "T", start)); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) || e.count() != 0 {
		t.Errorf("err %v, %d rows", err, e.count())
	}
}

func TestListFilters(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	mum, dad := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	// Lagos is UTC+1: 23:30 UTC on the 11th is the 12th in Lagos.
	day11 := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	day12 := time.Date(2026, 12, 11, 23, 30, 0, 0, time.UTC)
	day13 := time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)
	toMum := payout(u, mum, "Mum", 2_000_000, day12)
	toMum.Reference = "REF_100%_mum"
	toDad := payout(u, dad, "Dad", 1_000_000, day13)
	toDad.Reference = "REF-dad"
	e.record(salary(u, 50_000_000, "T-salary", day11), toMum, toDad, salary(other, 1, "T-other", day12))
	if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: toDad.Source, SourceID: toDad.SourceID, Status: contracts.TransactionFailed}); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		f    contracts.TransactionFilter
		want []string
	}{
		{"all, newest first", contracts.TransactionFilter{}, []string{"REF-dad", "REF_100%_mum", "T-salary"}},
		{"type", contracts.TransactionFilter{Type: contracts.TransactionBeneficiaryTransfer}, []string{"REF-dad", "REF_100%_mum"}},
		{"status", contracts.TransactionFilter{Status: contracts.TransactionFailed}, []string{"REF-dad"}},
		{"destination", contracts.TransactionFilter{DestinationID: &mum}, []string{"REF_100%_mum"}},
		{"from a Lagos day", contracts.TransactionFilter{From: ptr(time.Date(2026, 12, 12, 0, 0, 0, 0, lagos))},
			[]string{"REF-dad", "REF_100%_mum"}},
		{"to before a Lagos day", contracts.TransactionFilter{To: ptr(time.Date(2026, 12, 12, 0, 0, 0, 0, lagos))},
			[]string{"T-salary"}},
		{"search reference, any case", contracts.TransactionFilter{Search: "ref-DAD"}, []string{"REF-dad"}},
		{"search description", contracts.TransactionFilter{Search: "to mum"}, []string{"REF_100%_mum"}},
		{"percent is literal", contracts.TransactionFilter{Search: "%"}, []string{"REF_100%_mum"}},
		{"underscore is literal", contracts.TransactionFilter{Search: "_"}, []string{"REF_100%_mum"}},
		{"combined", contracts.TransactionFilter{Type: contracts.TransactionBeneficiaryTransfer, Status: contracts.TransactionPending,
			Search: "ref"}, []string{"REF_100%_mum"}},
		{"nothing", contracts.TransactionFilter{Type: contracts.TransactionWalletAllocation}, nil},
		{"someone else's destination", contracts.TransactionFilter{DestinationID: ptr(uuid.Must(uuid.NewV7()))}, nil},
	}
	for _, tt := range tests {
		if got := refs(e.list(u, tt.f)); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestListPages(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	var want []string
	// Two share a time, so the id breaks the tie.
	for i, at := range []time.Time{start, start, start.Add(time.Minute), start.Add(2 * time.Minute), start.Add(3 * time.Minute)} {
		x := salary(u, int64(i+1), "T-"+string(rune('a'+i)), at)
		e.record(x)
	}
	e.record(salary(other, 1, "T-other", start.Add(time.Hour)))
	all := e.list(u, contracts.TransactionFilter{Limit: 100})
	want = refs(all)
	if len(want) != 5 || all.NextBefore != nil {
		t.Fatalf("all %v, next %v", want, all.NextBefore)
	}
	var got []string
	var before *uuid.UUID
	for range 3 {
		page := e.list(u, contracts.TransactionFilter{Limit: 2, Before: before})
		got = append(got, refs(page)...)
		if before = page.NextBefore; before == nil {
			break
		}
	}
	if !slices.Equal(got, want) || before != nil {
		t.Errorf("paged %v, want %v", got, want)
	}
	if p := e.list(u, contracts.TransactionFilter{Limit: 5}); len(p.Transactions) != 5 || p.NextBefore != nil {
		t.Errorf("exact page: next %v", p.NextBefore)
	}
	otherRow := e.list(other, contracts.TransactionFilter{}).Transactions[0].ID
	if p := e.list(u, contracts.TransactionFilter{Before: &otherRow}); len(p.Transactions) != 0 {
		t.Errorf("someone else's cursor returned %v", refs(p))
	}
	if p := e.list(u, contracts.TransactionFilter{Limit: 0}); len(p.Transactions) != 5 {
		t.Errorf("default page size %d", len(p.Transactions))
	}
}
