package salary

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestIncomeDirectory(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := directory{e.svc}
	receive := func(code, ref string, amount int64) uuid.UUID {
		t.Helper()
		e.provider.AddPayment(payment(ref, code, amount))
		if err := e.svc.HandleWebhook(t.Context(), event(ref)); err != nil {
			t.Fatal(err)
		}
		var id uuid.UUID
		if err := e.pool.QueryRow(t.Context(), `SELECT id FROM salary.incomes WHERE provider_reference = $1`, ref).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ada, adaCode := e.active()
	_, bolaCode := e.active()
	first := receive(adaCode, "T-ada_1", 100)
	second := receive(bolaCode, "T-bola-1", 200)
	third := receive(adaCode, "T-ada-2", 300)
	if _, err := e.pool.Exec(t.Context(), `UPDATE salary.incomes SET split_status = 'split' WHERE id = $1`, first); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(t.Context(), `UPDATE salary.incomes SET paid_at = paid_at - interval '10 days' WHERE id = $1`, second); err != nil {
		t.Fatal(err)
	}

	ids := func(rs []contracts.IncomeRecord) []uuid.UUID {
		out := []uuid.UUID{}
		for _, r := range rs {
			out = append(out, r.ID)
		}
		return out
	}
	from := paidAt.Add(-24 * time.Hour)
	for _, tt := range []struct {
		name string
		q    contracts.IncomeQuery
		want []uuid.UUID
	}{
		{"everything, newest first", contracts.IncomeQuery{Limit: 10}, []uuid.UUID{third, second, first}},
		{"a page", contracts.IncomeQuery{Limit: 2}, []uuid.UUID{third, second}},
		{"the next page", contracts.IncomeQuery{Before: &second, Limit: 2}, []uuid.UUID{first}},
		{"one user", contracts.IncomeQuery{UserID: &ada, Limit: 10}, []uuid.UUID{third, first}},
		{"paid from", contracts.IncomeQuery{From: &from, Limit: 10}, []uuid.UUID{third, first}},
		{"paid before", contracts.IncomeQuery{To: &from, Limit: 10}, []uuid.UUID{second}},
		{"split", contracts.IncomeQuery{SplitStatus: contracts.IncomeSplit, Limit: 10}, []uuid.UUID{first}},
		{"unsplit", contracts.IncomeQuery{SplitStatus: contracts.IncomeUnsplit, Limit: 10}, []uuid.UUID{third, second}},
		{"reference, any case", contracts.IncomeQuery{Search: "t-BOLA", Limit: 10}, []uuid.UUID{second}},
		{"underscore is literal", contracts.IncomeQuery{Search: "a_1", Limit: 10}, []uuid.UUID{first}},
		{"no match", contracts.IncomeQuery{Search: "%", Limit: 10}, []uuid.UUID{}},
	} {
		got, err := d.ListIncomes(t.Context(), tt.q)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ids(got), tt.want) {
			t.Errorf("%s: got %v, want %v", tt.name, ids(got), tt.want)
		}
	}

	r, err := d.Income(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	if r.UserID != ada || r.Amount != 100 || r.Reference != "T-ada_1" || r.ProviderTransactionID != 4099260516 ||
		r.Channel != "dedicated_nuban" || !r.PaidAt.Equal(paidAt) || r.SplitStatus != contracts.IncomeSplit ||
		r.PaidAt.Location() != time.UTC {
		t.Errorf("income %+v", r)
	}
	if _, err := d.Income(t.Context(), uuid.Must(uuid.NewV7())); !errors.Is(err, contracts.ErrSalaryIncomeNotFound) {
		t.Errorf("unknown income: %v", err)
	}
}
