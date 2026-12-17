package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// configuration fakes the wallet, beneficiary and rule readers for one
// customer and records whom they were asked about.
type configuration struct {
	owner         uuid.UUID
	wallets       []contracts.Wallet
	beneficiaries []contracts.BeneficiaryResponse
	rules         []contracts.AdminRuleResponse
	asked         []uuid.UUID
}

func (f *configuration) ListWallets(_ context.Context, id uuid.UUID) ([]contracts.Wallet, error) {
	f.asked = append(f.asked, id)
	if id != f.owner {
		return nil, nil
	}
	return f.wallets, nil
}

func (f *configuration) ListBeneficiaries(_ context.Context, id uuid.UUID) ([]contracts.BeneficiaryResponse, error) {
	f.asked = append(f.asked, id)
	if id != f.owner {
		return nil, nil
	}
	return f.beneficiaries, nil
}

func (f *configuration) AllRules(_ context.Context, id uuid.UUID) ([]contracts.AdminRuleResponse, error) {
	f.asked = append(f.asked, id)
	if id != f.owner {
		return nil, nil
	}
	return f.rules, nil
}

func TestCustomerConfiguration(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 2)
	owner := e.customers.list[0]
	target := int64(50_000_000)
	deleted := start.Add(time.Hour)
	gone := "Car"
	e.config.owner = owner.ID
	e.config.wallets = []contracts.Wallet{{ID: uuid.Must(uuid.NewV7()), UserID: owner.ID, Name: "Rent", Category: "rent",
		TargetAmount: &target, Balance: 12_500_000, LedgerAccountID: uuid.Must(uuid.NewV7()), CreatedAt: start, UpdatedAt: start}}
	e.config.beneficiaries = []contracts.BeneficiaryResponse{{ID: uuid.Must(uuid.NewV7()), Name: "Mum", AccountNumber: "******6789"}}
	e.config.rules = []contracts.AdminRuleResponse{
		{RuleResponse: contracts.RuleResponse{ID: uuid.Must(uuid.NewV7()), Name: "Rent", Status: contracts.RulePaused}},
		{RuleResponse: contracts.RuleResponse{ID: uuid.Must(uuid.NewV7()), Name: "Car", Status: contracts.RuleActive,
			Destination: contracts.RuleDestination{Name: &gone}}, DeletedAt: &deleted},
	}

	var got contracts.AdminUserConfiguration
	if status, code := e.get("/v1/admin/users/"+owner.ID.String()+"/configuration", e.admin, &got); status != http.StatusOK {
		t.Fatalf("%d %s", status, code)
	}
	if got.Customer.ID != owner.ID || got.Customer.Email != owner.Email {
		t.Errorf("customer %+v", got.Customer)
	}
	w := got.Wallets
	if len(w) != 1 || w[0].Name != "Rent" || w[0].Balance != 12_500_000 || *w[0].TargetAmount != target {
		t.Errorf("wallets %+v", w)
	}
	if len(got.Beneficiaries) != 1 || got.Beneficiaries[0].AccountNumber != "******6789" {
		t.Errorf("beneficiaries %+v", got.Beneficiaries)
	}
	if len(got.Rules) != 2 || got.Rules[0].Status != contracts.RulePaused || got.Rules[0].DeletedAt != nil ||
		got.Rules[1].DeletedAt == nil || !got.Rules[1].DeletedAt.Equal(deleted) {
		t.Errorf("rules %+v", got.Rules)
	}
	for _, id := range e.config.asked {
		if id != owner.ID {
			t.Errorf("asked about %s, not the customer in the path", id)
		}
	}

	// A customer with nothing set up gets empty lists, not nulls.
	empty := e.customers.list[1].ID
	_, raw := e.getRaw("/v1/admin/users/"+empty.String()+"/configuration", e.admin)
	for _, field := range []string{`"wallets":[]`, `"beneficiaries":[]`, `"rules":[]`} {
		if !strings.Contains(raw, field) {
			t.Errorf("empty configuration %s lacks %s", raw, field)
		}
	}
}

func TestCustomerSplits(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 1)
	owner := e.customers.list[0].ID
	next := uuid.Must(uuid.NewV7())
	e.runs.history = contracts.SplitRunListResponse{Runs: []contracts.SplitRunSummary{{ID: uuid.Must(uuid.NewV7()),
		Counts: contracts.SplitItemCounts{Skipped: 1}}}, NextBefore: &next}
	var got contracts.SplitRunListResponse
	if status, code := e.get("/v1/admin/users/"+owner.String()+"/splits", e.admin, &got); status != http.StatusOK {
		t.Fatalf("%d %s", status, code)
	}
	if len(got.Runs) != 1 || got.Runs[0].Counts.Skipped != 1 || *got.NextBefore != next ||
		e.runs.historyOf != owner || e.runs.historyBefore != nil || e.runs.historyLimit != 20 {
		t.Errorf("page %+v, asked %s %v %d", got, e.runs.historyOf, e.runs.historyBefore, e.runs.historyLimit)
	}
	e.get("/v1/admin/users/"+owner.String()+"/splits?limit=5&before="+next.String(), e.admin, &got)
	if e.runs.historyBefore == nil || *e.runs.historyBefore != next || e.runs.historyLimit != 5 {
		t.Errorf("asked %v %d", e.runs.historyBefore, e.runs.historyLimit)
	}
}

func TestCustomerConfigurationRefusals(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 1)
	owner := e.customers.list[0].ID.String()
	user := "Bearer " + uuid.Must(uuid.NewV7()).String()
	unknown := uuid.Must(uuid.NewV7()).String()
	for _, tt := range []struct {
		path, auth string
		status     int
		code       string
	}{
		{"/v1/admin/users/" + owner + "/configuration", "", http.StatusUnauthorized, "unauthenticated"},
		{"/v1/admin/users/" + owner + "/configuration", user, http.StatusForbidden, "admin_required"},
		{"/v1/admin/users/" + owner + "/splits", user, http.StatusForbidden, "admin_required"},
		{"/v1/admin/users/" + unknown + "/configuration", e.admin, http.StatusNotFound, "user_not_found"},
		{"/v1/admin/users/" + unknown + "/splits", e.admin, http.StatusNotFound, "user_not_found"},
		{"/v1/admin/users/nope/configuration", e.admin, http.StatusNotFound, "user_not_found"},
		{"/v1/admin/users/nope/splits", e.admin, http.StatusNotFound, "user_not_found"},
		{"/v1/admin/users/" + owner + "/splits?limit=101", e.admin, http.StatusBadRequest, "invalid_input"},
		{"/v1/admin/users/" + owner + "/splits?before=x", e.admin, http.StatusBadRequest, "invalid_input"},
	} {
		if status, code := e.get(tt.path, tt.auth, nil); status != tt.status || code != tt.code {
			t.Errorf("%s: %d %q, want %d %q", tt.path, status, code, tt.status, tt.code)
		}
	}
	if e.runs.historyOf != uuid.Nil {
		t.Errorf("history read for a refused request: %s", e.runs.historyOf)
	}
}

func (e *env) getRaw(path, auth string) (int, string) {
	e.t.Helper()
	req := httptest.NewRequestWithContext(e.t.Context(), http.MethodGet, path, nil)
	req.Header.Set("Authorization", auth)
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}
