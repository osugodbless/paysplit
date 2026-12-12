package rules

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// setStatus moves rules straight to status, for tests that need one
// without going through the actions.
func (e *env) setStatus(status contracts.RuleStatus, ids ...uuid.UUID) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.t.Context(), `UPDATE rules.split_rules SET status = $1 WHERE id = ANY($2)`, status, ids); err != nil {
		e.t.Fatal(err)
	}
}

func TestListByStatus(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	draft, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "A"), 100, 3))
	active, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "B"), 100, 1))
	paused, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "C"), 100, 2))
	active2, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "D"), 100, 4))
	e.setStatus(contracts.RuleActive, active.ID, active2.ID)
	e.setStatus(contracts.RulePaused, paused.ID)

	tests := []struct {
		query string
		want  []uuid.UUID
	}{
		{"", []uuid.UUID{active.ID, paused.ID, draft.ID, active2.ID}},
		{"?status=active", []uuid.UUID{active.ID, active2.ID}},
		{"?status=paused", []uuid.UUID{paused.ID}},
		{"?status=draft", []uuid.UUID{draft.ID}},
	}
	for _, tt := range tests {
		if got := e.listIDs(u, tt.query); !sameOrder(got, tt.want) {
			t.Errorf("%q: %v, want %v", tt.query, got, tt.want)
		}
	}
	for _, q := range []string{"?status=deleted", "?status=Active", "?status=all"} {
		if r := e.do(http.MethodGet, "/v1/rules"+q, u, nil); r.status != http.StatusBadRequest || r.code != "invalid_input" || r.fields["status"] == "" {
			t.Errorf("%s: %d %s %v", q, r.status, r.code, r.fields)
		}
	}
}
