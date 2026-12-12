package rules

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func (e *env) order(u uuid.UUID) []uuid.UUID { return e.listIDs(u, "") }

func (e *env) listIDs(u uuid.UUID, query string) []uuid.UUID {
	e.t.Helper()
	r := e.do(http.MethodGet, "/v1/rules"+query, u, nil)
	var list contracts.RuleListResponse
	if err := json.Unmarshal(r.raw, &list); err != nil {
		e.t.Fatal(err)
	}
	ids := make([]uuid.UUID, 0, len(list.Rules))
	for _, x := range list.Rules {
		ids = append(ids, x.ID)
	}
	return ids
}

func sameOrder(got, want []uuid.UUID) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestChangePriority(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	a, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "A"), 100, 1))
	e.clock.Advance(time.Minute)
	b, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "B"), 100, 2))
	e.clock.Advance(time.Minute)
	c, _ := e.create(u, percent(contracts.RuleToBeneficiary, e.add(e.benefs, u, "C"), 100, 2))
	if got := e.order(u); !sameOrder(got, []uuid.UUID{a.ID, b.ID, c.ID}) {
		t.Fatalf("start order %v", got)
	}

	// C joins A at priority 1 but stays behind it: A is older.
	e.clock.Advance(time.Minute)
	r := e.do(http.MethodPatch, "/v1/rules/"+c.ID.String()+"/priority", u, map[string]int{"priority": 1})
	var got contracts.RuleResponse
	_ = json.Unmarshal(r.raw, &got)
	if r.status != http.StatusOK || got.Priority != 1 || !got.UpdatedAt.Equal(start.Add(3*time.Minute)) ||
		!got.CreatedAt.Equal(c.CreatedAt) || *got.Destination.Name != "C" {
		t.Fatalf("move C: %d %s %+v", r.status, r.code, got)
	}
	if got := e.order(u); !sameOrder(got, []uuid.UUID{a.ID, c.ID, b.ID}) {
		t.Errorf("after moving C: %v", got)
	}

	// A drops to the end.
	if r := e.do(http.MethodPatch, "/v1/rules/"+a.ID.String()+"/priority", u, map[string]int{"priority": 10}); r.status != http.StatusOK {
		t.Fatalf("move A: %d %s", r.status, r.code)
	}
	if got := e.order(u); !sameOrder(got, []uuid.UUID{c.ID, b.ID, a.ID}) {
		t.Errorf("after moving A: %v", got)
	}

	events := e.auditor.Events()
	last := events[len(events)-1]
	if len(events) != 5 || last.Action != "rule.priority_changed" || last.EntityID != a.ID || last.ActorID != u ||
		last.Metadata["from"] != "1" || last.Metadata["to"] != "10" {
		t.Fatalf("audit: %d events, last %+v", len(events), last)
	}

	// The priority it already has: nothing changes, nothing is audited.
	e.clock.Advance(time.Minute)
	r = e.do(http.MethodPatch, "/v1/rules/"+b.ID.String()+"/priority", u, map[string]int{"priority": 2})
	_ = json.Unmarshal(r.raw, &got)
	if r.status != http.StatusOK || got.Priority != 2 || !got.UpdatedAt.Equal(b.UpdatedAt) || len(e.auditor.Events()) != 5 {
		t.Errorf("same priority: %d %+v, %d events", r.status, got, len(e.auditor.Events()))
	}
}

func TestChangePriorityRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	mine, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "A"), 100, 3))
	path := "/v1/rules/" + mine.ID.String() + "/priority"

	tests := []struct {
		name   string
		user   uuid.UUID
		path   string
		body   any
		status int
		code   string
	}{
		{"priority 0", u, path, map[string]int{"priority": 0}, http.StatusBadRequest, "invalid_input"},
		{"priority 11", u, path, map[string]int{"priority": 11}, http.StatusBadRequest, "invalid_input"},
		{"missing priority", u, path, map[string]int{}, http.StatusBadRequest, "invalid_input"},
		{"unknown field", u, path, map[string]any{"priority": 2, "status": "active"}, http.StatusBadRequest, "malformed_body"},
		{"someone else's rule", other, path, map[string]int{"priority": 1}, http.StatusNotFound, "rule_not_found"},
		{"missing rule", u, "/v1/rules/" + uuid.Must(uuid.NewV7()).String() + "/priority", map[string]int{"priority": 1}, http.StatusNotFound, "rule_not_found"},
		{"bad id", u, "/v1/rules/nope/priority", map[string]int{"priority": 1}, http.StatusNotFound, "rule_not_found"},
	}
	for _, tt := range tests {
		r := e.do(http.MethodPatch, tt.path, tt.user, tt.body)
		if r.status != tt.status || r.code != tt.code {
			t.Errorf("%s: %d %s, want %d %s", tt.name, r.status, r.code, tt.status, tt.code)
		}
		if tt.code == "invalid_input" && r.fields["priority"] == "" {
			t.Errorf("%s: fields %v", tt.name, r.fields)
		}
	}
	if got, _ := e.svc.Get(t.Context(), contracts.Principal{UserID: u}, mine.ID); got.Priority != 3 {
		t.Errorf("priority changed to %d", got.Priority)
	}
	if n := len(e.auditor.Events()); n != 1 {
		t.Errorf("audit events = %d, want 1", n)
	}
}
