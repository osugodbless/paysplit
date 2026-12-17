package payins

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// runs holds the split run of each income and counts batch lookups.
type runs struct {
	mu       sync.Mutex
	byIncome map[uuid.UUID]contracts.SplitRunResponse
	batches  int
}

func summary(r contracts.SplitRunResponse) contracts.SplitRunSummary {
	return contracts.SplitRunSummary{ID: r.ID, IncomeID: r.IncomeID, Trigger: r.Trigger, Status: r.Status, Base: r.Base,
		Available: r.Available, ToWallets: r.ToWallets, ToBeneficiaries: r.ToBeneficiaries, Remainder: r.Remainder,
		Counts: r.Counts, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

func (f *runs) RunsForIncomes(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]contracts.SplitRunSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batches++
	out := map[uuid.UUID]contracts.SplitRunSummary{}
	for _, id := range ids {
		if r, ok := f.byIncome[id]; ok {
			out[id] = summary(r)
		}
	}
	return out, nil
}

func (f *runs) RunForIncome(_ context.Context, id uuid.UUID) (*contracts.SplitRunResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r, ok := f.byIncome[id]; ok {
		return &r, nil
	}
	return nil, nil
}

func (f *runs) History(context.Context, uuid.UUID, *uuid.UUID, int) (contracts.SplitRunListResponse, error) {
	return contracts.SplitRunListResponse{}, nil
}

func (e *env) detail(id uuid.UUID) (contracts.PayinDetailResponse, string) {
	e.t.Helper()
	r := e.do(http.MethodGet, "/v1/admin/payins/"+id.String(), e.adminToken(), nil)
	if r.status != http.StatusOK {
		e.t.Fatalf("get: %d %s", r.status, r.code)
	}
	var p contracts.PayinDetailResponse
	if err := json.Unmarshal(r.raw, &p); err != nil {
		e.t.Fatal(err)
	}
	return p, string(r.raw)
}

// A pay-in shows the split its income started: pending while a transfer
// is unconfirmed, the remainder left in the salary account, and in the
// detail each rule's requested, available and actual kobo with skip reasons.
func TestPayinSplits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(true, contracts.SalaryAccountActive)
	split, _ := e.create(u, 50_000_000)
	unsplit, _ := e.create(u, 20_000_000)
	processing, _ := e.create(u, 10_000_000)
	in := e.salary.record(u, split.Reference, 50_000_000)
	e.salary.record(u, unsplit.Reference, 20_000_000)

	skip := "insufficient_funds"
	fixed := int64(60_000_000)
	run := contracts.SplitRunResponse{ID: uuid.Must(uuid.NewV7()), IncomeID: in.ID, Trigger: "automatic", Status: "pending",
		Base: 50_000_000, Available: 50_000_000, ToWallets: 15_000_000, ToBeneficiaries: 2_000_000, Remainder: 33_000_000,
		Counts: contracts.SplitItemCounts{Successful: 1, Pending: 1, Skipped: 1},
		Items: []contracts.SplitItemResponse{
			{Position: 1, RuleName: "Rent", Requested: 15_000_000, Available: 50_000_000, Actual: 15_000_000, Status: "successful"},
			{Position: 2, RuleName: "Mum", Requested: 2_000_000, Available: 35_000_000, Actual: 2_000_000, Status: "pending"},
			{Position: 3, RuleName: "Car", Amount: &fixed, Requested: 60_000_000, Available: 33_000_000, Status: "skipped", SkipReason: &skip},
		}}
	e.runs.byIncome[in.ID] = run

	r := e.do(http.MethodGet, "/v1/admin/payins", e.adminToken(), nil)
	var list contracts.PayinListResponse
	if err := json.Unmarshal(r.raw, &list); err != nil || r.status != http.StatusOK {
		t.Fatalf("list: %d %v", r.status, err)
	}
	byID := map[uuid.UUID]contracts.PayinResponse{}
	for _, p := range list.Payins {
		byID[p.ID] = p
	}
	if s := byID[split.ID].Split; s == nil || s.Status != "pending" || s.Remainder != 33_000_000 || s.Counts.Pending != 1 {
		t.Errorf("split pay-in in the list: %+v", s)
	}
	if byID[unsplit.ID].Split != nil || byID[processing.ID].Split != nil || byID[processing.ID].Status != contracts.PayinProcessing {
		t.Errorf("unsplit %+v, processing %+v", byID[unsplit.ID], byID[processing.ID])
	}
	if e.runs.batches != 1 {
		t.Errorf("%d run lookups for one page", e.runs.batches)
	}

	got, _ := e.detail(split.ID)
	if got.Status != contracts.PayinConfirmed || got.Split == nil || got.Split.Status != "pending" ||
		got.Split.Remainder != 33_000_000 || got.Split.Base != 50_000_000 || len(got.SplitItems) != 3 {
		t.Fatalf("detail %+v", got)
	}
	mum, car := got.SplitItems[1], got.SplitItems[2]
	if mum.Status != "pending" || mum.Requested != 2_000_000 || mum.Actual != 2_000_000 {
		t.Errorf("pending item shown as %+v", mum)
	}
	if car.Status != "skipped" || car.SkipReason == nil || *car.SkipReason != skip || car.Requested != 60_000_000 ||
		car.Available != 33_000_000 || car.Actual != 0 {
		t.Errorf("skipped item %+v", car)
	}
	for _, id := range []uuid.UUID{unsplit.ID, processing.ID} {
		d, raw := e.detail(id)
		if d.Split != nil || d.SplitItems == nil || len(d.SplitItems) != 0 {
			t.Errorf("no split: %s", raw)
		}
	}
}
