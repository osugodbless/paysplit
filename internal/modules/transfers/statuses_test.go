package transfers

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestLatestPayouts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.provider.Fail = func(op string) error {
		if op == "InitiateTransfer" {
			return errors.New("connection reset")
		}
		return nil
	}
	retried := e.queue(e.user(), 5_000_000)
	e.send()
	e.clock.Set(start.Add(notFoundGrace))
	if out := e.reconcile(); out.Retried != 1 {
		t.Fatalf("pass %+v", out)
	}
	e.provider.Fail = nil
	queued := e.queue(e.user(), 1_000)
	none := uuid.Must(uuid.NewV7())

	got, err := e.m.service.LatestPayouts(t.Context(), []uuid.UUID{retried, queued, none})
	if err != nil {
		t.Fatal(err)
	}
	latest := e.attempts(retried)[1]
	if len(got) != 2 {
		t.Fatalf("%d payouts: %+v", len(got), got)
	}
	if p := got[retried]; p.Attempt != 2 || p.Status != "queued" || p.TransferID != latest.ID || p.Reference != latest.Reference {
		t.Errorf("retried %+v", p)
	}
	if p := got[queued]; p.Attempt != 1 || p.Status != "queued" {
		t.Errorf("queued %+v", p)
	}
	if got, err := e.m.service.LatestPayouts(t.Context(), nil); err != nil || len(got) != 0 {
		t.Errorf("no items: %v %v", got, err)
	}
}
