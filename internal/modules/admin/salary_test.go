package admin

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// incomes keeps receipts newest first and remembers the last query.
type incomes struct {
	list []contracts.IncomeRecord
	last contracts.IncomeQuery
}

func (f *incomes) ListIncomes(_ context.Context, q contracts.IncomeQuery) ([]contracts.IncomeRecord, error) {
	f.last = q
	var out []contracts.IncomeRecord
	for _, r := range f.list {
		if q.Before != nil && r.ID.String() >= q.Before.String() || q.UserID != nil && r.UserID != *q.UserID {
			continue
		}
		if len(out) == q.Limit {
			break
		}
		out = append(out, r)
	}
	return out, nil
}

func (f *incomes) Income(_ context.Context, id uuid.UUID) (contracts.IncomeRecord, error) {
	for _, r := range f.list {
		if r.ID == id {
			return r, nil
		}
	}
	return contracts.IncomeRecord{}, contracts.ErrSalaryIncomeNotFound
}

// runs holds the run of each split income and counts batch lookups.
type runs struct {
	byIncome map[uuid.UUID]contracts.SplitRunResponse
	batches  int

	history       contracts.SplitRunListResponse
	historyOf     uuid.UUID
	historyBefore *uuid.UUID
	historyLimit  int
}

func (f *runs) RunsForIncomes(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]contracts.SplitRunSummary, error) {
	f.batches++
	out := map[uuid.UUID]contracts.SplitRunSummary{}
	for _, id := range ids {
		if r, ok := f.byIncome[id]; ok {
			out[id] = contracts.SplitRunSummary{ID: r.ID, IncomeID: id, Status: r.Status}
		}
	}
	return out, nil
}

func (f *runs) History(_ context.Context, userID uuid.UUID, before *uuid.UUID, limit int) (contracts.SplitRunListResponse, error) {
	f.historyOf, f.historyBefore, f.historyLimit = userID, before, limit
	return f.history, nil
}

func (f *runs) RunForIncome(_ context.Context, id uuid.UUID) (*contracts.SplitRunResponse, error) {
	if r, ok := f.byIncome[id]; ok {
		return &r, nil
	}
	return nil, nil
}

// withIncomes gives the first customer n receipts, newest first; the even
// ones are split.
func (e *env) withIncomes(n int) []contracts.IncomeRecord {
	owner := e.customers.list[0].ID
	for i := range n {
		r := contracts.IncomeRecord{ID: uuid.Must(uuid.NewV7()), UserID: owner, Amount: int64(1000 * (i + 1)),
			Reference: "T-" + string(rune('a'+i)), ProviderTransactionID: 4099260516, Channel: "dedicated_nuban",
			PaidAt: start.Add(time.Duration(i) * time.Hour), RecordedAt: start, SplitStatus: contracts.IncomeUnsplit}
		if i%2 == 0 {
			r.SplitStatus = contracts.IncomeSplit
			reason := "insufficient_funds"
			e.runs.byIncome[r.ID] = contracts.SplitRunResponse{ID: uuid.Must(uuid.NewV7()), IncomeID: r.ID, Status: "successful",
				Items: []contracts.SplitItemResponse{{RuleName: "Rent", Status: "skipped", SkipReason: &reason}}}
		}
		e.incomes.list = append([]contracts.IncomeRecord{r}, e.incomes.list...)
	}
	return e.incomes.list
}

func TestListSalaryTransactions(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	all := e.withIncomes(3)
	var page contracts.AdminSalaryTransactionList
	if code, _ := e.get("/v1/admin/salary-transactions?limit=2", e.admin, &page); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if len(page.Transactions) != 2 || page.NextBefore == nil || *page.NextBefore != all[1].ID || e.runs.batches != 1 {
		t.Fatalf("first page %+v, %d run lookups", page, e.runs.batches)
	}
	owner := e.customers.list[0]
	for i, tx := range page.Transactions {
		want := all[i]
		if tx.ID != want.ID || tx.Amount != want.Amount || tx.Reference != want.Reference || tx.SplitStatus != want.SplitStatus ||
			tx.Customer.ID != owner.ID || tx.Customer.Email != owner.Email || (tx.Split != nil) != (want.SplitStatus == contracts.IncomeSplit) {
			t.Errorf("row %d: %+v, want %+v", i, tx, want)
		}
	}
	e.get("/v1/admin/salary-transactions?limit=2&before="+page.NextBefore.String(), e.admin, &page)
	if len(page.Transactions) != 1 || page.Transactions[0].ID != all[2].ID || page.NextBefore != nil {
		t.Errorf("last page %+v", page)
	}

	e.get("/v1/admin/salary-transactions?user_id="+owner.ID.String()+"&from=2026-12-01&to=2026-12-02&status=split&search=%20T-a%20", e.admin, &page)
	q := e.incomes.last
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, lagos)
	if q.UserID == nil || *q.UserID != owner.ID || !q.From.Equal(from) || !q.To.Equal(from.AddDate(0, 0, 2)) ||
		q.SplitStatus != contracts.IncomeSplit || q.Search != "T-a" || q.Limit != 21 {
		t.Errorf("query %+v", q)
	}
	e.get("/v1/admin/salary-transactions?user_id="+uuid.Must(uuid.NewV7()).String(), e.admin, &page)
	if page.Transactions == nil || len(page.Transactions) != 0 {
		t.Errorf("nothing found: %#v", page.Transactions)
	}
}

func TestGetSalaryTransaction(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 1)
	all := e.withIncomes(2)
	split, unsplit := all[1], all[0]
	var got contracts.AdminSalaryTransactionDetail
	if code, _ := e.get("/v1/admin/salary-transactions/"+split.ID.String(), e.admin, &got); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if got.ProviderTransactionID != 4099260516 || got.Channel != "dedicated_nuban" || got.Reference != split.Reference ||
		got.Customer.ID != split.UserID || got.Split == nil || len(got.Split.Items) != 1 ||
		*got.Split.Items[0].SkipReason != "insufficient_funds" {
		t.Errorf("split receipt %+v", got)
	}
	got = contracts.AdminSalaryTransactionDetail{}
	e.get("/v1/admin/salary-transactions/"+unsplit.ID.String(), e.admin, &got)
	if got.Split != nil || got.SplitStatus != contracts.IncomeUnsplit {
		t.Errorf("unsplit receipt %+v", got)
	}
}

func TestSalaryTransactionRefusals(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 1)
	e.withIncomes(1)
	user := "Bearer " + uuid.Must(uuid.NewV7()).String()
	for _, tt := range []struct {
		path, auth string
		status     int
		code       string
	}{
		{"/v1/admin/salary-transactions", "", http.StatusUnauthorized, "unauthenticated"},
		{"/v1/admin/salary-transactions", user, http.StatusForbidden, "admin_required"},
		{"/v1/admin/salary-transactions/" + e.incomes.list[0].ID.String(), user, http.StatusForbidden, "admin_required"},
		{"/v1/admin/salary-transactions/nope", e.admin, http.StatusNotFound, "salary_income_not_found"},
		{"/v1/admin/salary-transactions/" + uuid.Must(uuid.NewV7()).String(), e.admin, http.StatusNotFound, "salary_income_not_found"},
		{"/v1/admin/salary-transactions?user_id=ada", e.admin, http.StatusBadRequest, "invalid_input"},
		{"/v1/admin/salary-transactions?status=failed", e.admin, http.StatusBadRequest, "invalid_input"},
		{"/v1/admin/salary-transactions?from=14-12-2026", e.admin, http.StatusBadRequest, "invalid_input"},
		{"/v1/admin/salary-transactions?from=2026-12-14&to=2026-12-13", e.admin, http.StatusBadRequest, "invalid_input"},
		{"/v1/admin/salary-transactions?search=", e.admin, http.StatusBadRequest, "invalid_input"},
		{"/v1/admin/salary-transactions?limit=0", e.admin, http.StatusBadRequest, "invalid_input"},
		{"/v1/admin/salary-transactions?before=x", e.admin, http.StatusBadRequest, "invalid_input"},
	} {
		if status, code := e.get(tt.path, tt.auth, nil); status != tt.status || code != tt.code {
			t.Errorf("%s: %d %q, want %d %q", tt.path, status, code, tt.status, tt.code)
		}
	}
	// A one-day range is valid.
	if status, _ := e.get("/v1/admin/salary-transactions?from=2026-12-14&to=2026-12-14", e.admin, nil); status != http.StatusOK {
		t.Errorf("one day: %d", status)
	}
}
