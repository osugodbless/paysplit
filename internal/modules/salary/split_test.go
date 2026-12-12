package salary

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

// heard records the incomes a listener is told about, and whether each was
// already committed when it heard.
type heard struct {
	e         *env
	mu        sync.Mutex
	incomes   []contracts.SalaryIncome
	committed []bool
}

func (h *heard) OnIncomeReceived(ctx context.Context, in contracts.SalaryIncome) {
	var n int
	// The pool, not a transaction: what another session sees.
	_ = h.e.pool.QueryRow(ctx, `SELECT count(*) FROM salary.incomes WHERE id = $1`, in.ID).Scan(&n)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.incomes = append(h.incomes, in)
	h.committed = append(h.committed, n == 1)
}

func TestIncomeListenersHearEachNewIncomeOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := &heard{e: e}
	e.svc.incomeListeners = append(e.svc.incomeListeners, h)
	u, code := e.active()

	e.provider.AddPayment(payment("ref-once", code, 2500000))
	for range 2 {
		if err := e.svc.HandleWebhook(t.Context(), event("ref-once")); err != nil {
			t.Fatal(err)
		}
	}
	e.provider.AddPayment(payment("ref-race", code, 700))
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() { errs[i] = e.svc.HandleWebhook(t.Context(), event("ref-race")) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}

	if len(h.incomes) != 2 {
		t.Fatalf("heard %d incomes, want 2", len(h.incomes))
	}
	for i, want := range []struct {
		ref    string
		amount int64
	}{{"ref-once", 2500000}, {"ref-race", 700}} {
		in := h.incomes[i]
		if in.Reference != want.ref || in.Amount != want.amount || in.UserID != u || in.ID == uuid.Nil || !h.committed[i] {
			t.Errorf("income %d: %+v committed %v", i, in, h.committed[i])
		}
	}
}

func TestLockAndMarkIncomeSplit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, code := e.active()
	e.provider.AddPayment(payment("ref-split", code, 900))
	if err := e.svc.HandleWebhook(t.Context(), event("ref-split")); err != nil {
		t.Fatal(err)
	}
	in, err := e.svc.store.incomeByReference(t.Context(), "ref-split")
	if err != nil || in == nil {
		t.Fatal(in, err)
	}
	a, _ := e.svc.store.get(t.Context(), u)
	ports := incomes{e.svc}
	uow := database.NewUnitOfWork(e.pool)

	for name, ids := range map[string][2]uuid.UUID{
		"someone else's": {uuid.Must(uuid.NewV7()), in.ID},
		"unknown":        {u, uuid.Must(uuid.NewV7())},
	} {
		if _, err := ports.LockIncome(t.Context(), ids[0], ids[1]); !errors.Is(err, contracts.ErrSalaryIncomeNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}

	err = uow.Do(t.Context(), func(ctx context.Context) error {
		got, err := ports.LockIncome(ctx, u, in.ID)
		if err != nil {
			return err
		}
		if got.Split || got.Income.Amount != 900 || got.Income.ID != in.ID || got.SalaryLedgerAccountID != *a.LedgerID {
			t.Errorf("locked %+v", got)
		}
		var locked bool
		// Another session can't take the row while the split holds it.
		if err := e.pool.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM salary.incomes WHERE id = $1 FOR UPDATE SKIP LOCKED)`,
			in.ID).Scan(&locked); err != nil {
			return err
		}
		if !locked {
			t.Error("the income was not locked")
		}
		return ports.MarkSplit(ctx, in.ID)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ports.LockIncome(t.Context(), u, in.ID); err != nil || !got.Split {
		t.Errorf("after the split: %+v %v", got, err)
	}
	if err := ports.MarkSplit(t.Context(), in.ID); !errors.Is(err, contracts.ErrIncomeAlreadySplit) {
		t.Errorf("split twice: %v", err)
	}
	if rows := e.incomes(); len(rows) != 1 || rows[0].status != "split" {
		t.Errorf("incomes %+v", rows)
	}
}
