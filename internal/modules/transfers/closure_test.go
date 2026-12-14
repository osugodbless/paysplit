package transfers

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestTransfersClosureCheck(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, other := e.user(), e.user()
	check := e.m.ClosureCheck()
	blockers := func() []contracts.ClosureBlocker {
		t.Helper()
		got, err := check.ClosureBlockers(t.Context(), u)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := blockers(); got != nil {
		t.Errorf("no transfers: %+v", got)
	}
	e.queue(other, 100)
	first := e.queue(u, 100)
	if got := blockers(); !slices.Equal(got, []contracts.ClosureBlocker{{Code: contracts.BlockerTransfersPending,
		Message: "1 transfer to a beneficiary is still on its way."}}) {
		t.Errorf("one queued: %+v", got)
	}
	second := e.queue(u, 200)
	for _, status := range []Status{StatusSending, StatusSubmitted, StatusUnknown} {
		e.setItemStatus(second, status)
		if got := blockers(); !slices.Equal(got, []contracts.ClosureBlocker{{Code: contracts.BlockerTransfersPending,
			Message: "2 transfers to beneficiaries are still on their way."}}) {
			t.Errorf("queued and %s: %+v", status, got)
		}
	}
	e.setItemStatus(first, StatusFailed)
	e.setItemStatus(second, StatusSuccessful)
	if got := blockers(); got != nil {
		t.Errorf("settled: %+v", got)
	}
}

// setItemStatus moves the item's transfer straight to status, with the
// fields that status needs.
func (e *env) setItemStatus(item uuid.UUID, status Status) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.t.Context(), `
		UPDATE transfers.transfers
		   SET status = $2, sent_at = COALESCE(sent_at, now()), transfer_code = COALESCE(transfer_code, 'TRF_test'),
		       failure_reason = CASE WHEN $2 = 'failed' THEN 'rejected' END,
		       next_check_at = CASE WHEN $2 IN ('sending', 'submitted', 'unknown') THEN now() END
		 WHERE item_id = $1`, item, status); err != nil {
		e.t.Fatal(err)
	}
}
