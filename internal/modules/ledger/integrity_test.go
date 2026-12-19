package ledger

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// corrupt runs sql with the ledger's triggers switched off, as only a
// broken migration, a manual fix or a bug that bypassed them could.
func (f *fixture) corrupt(sql string, args ...any) {
	f.t.Helper()
	tx, err := f.pool.Begin(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(f.t.Context())) }()
	if _, err := tx.Exec(f.t.Context(), `SET LOCAL session_replication_role = replica`); err != nil {
		f.t.Fatal(err)
	}
	if _, err := tx.Exec(f.t.Context(), sql, args...); err != nil {
		f.t.Fatal(err)
	}
	if err := tx.Commit(f.t.Context()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) integrity() []contracts.ReconciliationFinding {
	f.t.Helper()
	out, err := integrity{db: f.pool}.Check(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func TestIntegrityFindsEachMismatch(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	salary, wallet := f.open("salary"), f.open("wallet")
	f.fund(salary.ID, 10_000)
	j, err := f.ledger.Post(t.Context(), move("split-1", salary.ID, wallet.ID, 3_000))
	if err != nil {
		t.Fatal(err)
	}
	if got := f.integrity(); len(got) != 0 {
		t.Fatalf("a healthy ledger: %+v", got)
	}
	if (integrity{}).Name() != "ledger" {
		t.Error("name")
	}

	// A cached balance nudged by 1 kobo.
	f.corrupt(`UPDATE ledger.accounts SET balance = balance + 1 WHERE id = $1`, wallet.ID)
	got := f.integrity()
	if len(got) != 1 || got[0] != (contracts.ReconciliationFinding{Kind: contracts.FindingBalanceDrift, EntityType: "ledger_account",
		EntityID: wallet.ID, Expected: 3_000, Actual: 3_001, Detail: "cached balance 3001, its 1 entries sum to 3000"}) {
		t.Errorf("balance drift: %+v", got)
	}
	f.corrupt(`UPDATE ledger.accounts SET balance = balance - 1 WHERE id = $1`, wallet.ID)

	// An entry's amount changed after the fact: its journal no longer sums
	// to zero, the account's balance and the entry's running balance drift.
	var entry uuid.UUID
	if err := f.pool.QueryRow(t.Context(), `SELECT id FROM ledger.entries WHERE journal_id = $1 AND account_id = $2`,
		j.ID, wallet.ID).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	f.corrupt(`UPDATE ledger.entries SET amount = 2500 WHERE id = $1`, entry)
	got = f.integrity()
	kinds := map[string]contracts.ReconciliationFinding{}
	for _, x := range got {
		kinds[x.Kind] = x
	}
	if len(got) != 3 {
		t.Fatalf("edited entry: %+v", got)
	}
	if x := kinds[contracts.FindingJournalUnbalanced]; x.EntityID != j.ID || x.EntityType != "ledger_journal" || x.Expected != 0 || x.Actual != -500 {
		t.Errorf("unbalanced journal %+v", x)
	}
	if x := kinds[contracts.FindingBalanceDrift]; x.EntityID != wallet.ID || x.Expected != 2_500 || x.Actual != 3_000 {
		t.Errorf("balance drift %+v", x)
	}
	if x := kinds[contracts.FindingEntryBalanceDrift]; x.EntityID != entry || x.EntityType != "ledger_entry" || x.Expected != 2_500 || x.Actual != 3_000 {
		t.Errorf("entry balance drift %+v", x)
	}

	// A journal with one entry, and one with none.
	lone, empty := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	f.corrupt(`INSERT INTO ledger.journals (id, reference, kind, created_at) VALUES ($1, 'lone', 'k', $3), ($2, 'empty', 'k', $3)`,
		lone, empty, start)
	f.corrupt(`INSERT INTO ledger.entries (id, journal_id, account_id, amount, balance, created_at) VALUES ($1, $2, $3, 1, 1, $4)`,
		uuid.Must(uuid.NewV7()), lone, f.funding.ID, start)
	var journals []uuid.UUID
	for _, x := range f.integrity() {
		if x.Kind == contracts.FindingJournalUnbalanced {
			journals = append(journals, x.EntityID)
		}
	}
	for _, want := range []uuid.UUID{j.ID, lone, empty} {
		if !slices.Contains(journals, want) {
			t.Errorf("journal %s not found among %v", want, journals)
		}
	}
}
