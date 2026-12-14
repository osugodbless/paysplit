package kyc

import (
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// The batch lookup agrees with the one-user lookup for every status.
func TestEligibilities(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	statuses := []contracts.KYCStatus{contracts.KYCInProgress, contracts.KYCPendingReview, contracts.KYCActionRequired,
		contracts.KYCApproved, contracts.KYCRejected, contracts.KYCReverificationRequired, contracts.KYCApproved}
	var ids []uuid.UUID
	for _, st := range statuses {
		id := uuid.Must(uuid.NewV7())
		var approvedAt any
		if st == contracts.KYCApproved {
			approvedAt = t0
		}
		if _, err := e.pool.Exec(t.Context(), `INSERT INTO kyc.profiles (user_id, status, approved_at, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $4)`, id, st, approvedAt, t0); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	ids = append(ids, uuid.Must(uuid.NewV7()))

	got, err := e.svc.Eligibilities(t.Context(), ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(ids) {
		t.Fatalf("%d statuses for %d ids", len(got), len(ids))
	}
	for _, id := range ids {
		want, err := e.svc.Eligibility(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if got[id] != want {
			t.Errorf("%v: batch %+v, one by one %+v", id, got[id], want)
		}
	}
	if got[ids[len(ids)-1]].Status != contracts.KYCNotStarted {
		t.Errorf("a user with no profile: %+v", got[ids[len(ids)-1]])
	}
	if empty, err := e.svc.Eligibilities(t.Context(), nil); err != nil || len(empty) != 0 {
		t.Errorf("no ids: %v, %v", empty, err)
	}
	if n, err := e.svc.CountApproved(t.Context()); err != nil || n != 2 {
		t.Errorf("approved %d, %v", n, err)
	}
}
