package salary

import (
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestDirectory(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := directory{e.svc}
	if got, err := d.Received(t.Context()); err != nil || got != (contracts.SalaryTotals{}) {
		t.Fatalf("nothing received yet: %+v, %v", got, err)
	}
	active, code := e.active()
	for i, amount := range []int64{100, 700_000} {
		ref := "T-dir-" + string(rune('a'+i))
		e.provider.AddPayment(payment(ref, code, amount))
		if err := e.svc.HandleWebhook(t.Context(), event(ref)); err != nil {
			t.Fatal(err)
		}
	}
	closed, _ := e.active()
	e.closeAccount(closed)
	none := uuid.Must(uuid.NewV7())

	got, err := d.AccountStatuses(t.Context(), []uuid.UUID{active, closed, none})
	if err != nil {
		t.Fatal(err)
	}
	want := map[uuid.UUID]contracts.SalaryAccountStatus{active: contracts.SalaryAccountActive,
		closed: contracts.SalaryAccountClosed, none: contracts.SalaryAccountNotStarted}
	if len(got) != len(want) {
		t.Errorf("statuses %v", got)
	}
	for id, st := range want {
		if got[id] != st {
			t.Errorf("%v: %s, want %s", id, got[id], st)
		}
	}
	if total, err := d.Received(t.Context()); err != nil || total != (contracts.SalaryTotals{Amount: 700_100, Payments: 2}) {
		t.Errorf("received %+v, %v", total, err)
	}
}
