package rules

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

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

// kyc approves the users in approved; everyone else gets ErrKYCRequired.
// delay holds each check open, so concurrent moves overlap between
// reading the rule and writing it.
type kyc struct {
	mu       sync.Mutex
	approved map[uuid.UUID]bool
	delay    time.Duration
}

func (k *kyc) set(u uuid.UUID, ok bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.approved[u] = ok
}

func (k *kyc) RequireFinancial(_ context.Context, u uuid.UUID) error {
	k.mu.Lock()
	ok, delay := k.approved[u], k.delay
	k.mu.Unlock()
	time.Sleep(delay)
	if !ok {
		return contracts.ErrKYCRequired
	}
	return nil
}

func (k *kyc) Eligibility(ctx context.Context, u uuid.UUID) (contracts.EligibilityStatus, error) {
	err := k.RequireFinancial(ctx, u)
	return contracts.EligibilityStatus{CanUseFinancialActions: err == nil}, nil
}

func (e *env) act(u, id uuid.UUID, action string) (contracts.RuleResponse, reply) {
	e.t.Helper()
	r := e.do(http.MethodPost, "/v1/rules/"+id.String()+"/"+action, u, nil)
	var out contracts.RuleResponse
	if r.status == http.StatusOK {
		if err := json.Unmarshal(r.raw, &out); err != nil {
			e.t.Fatal(err)
		}
	}
	return out, r
}

func (e *env) statusOf(id uuid.UUID) contracts.RuleStatus {
	e.t.Helper()
	var s contracts.RuleStatus
	if err := e.pool.QueryRow(e.t.Context(), `SELECT status FROM rules.split_rules WHERE id = $1`, id).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	return s
}

func TestActivationNeedsVerification(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	rule, _ := e.create(u, percent(contracts.RuleToWallet, e.add(e.wallets, u, "Rent"), 2500, 1))

	// A direct API call before verification is refused on the server.
	if _, r := e.act(u, rule.ID, "activate"); r.status != http.StatusForbidden || r.code != "kyc_required" {
		t.Fatalf("unverified: %d %s", r.status, r.code)
	}
	if s := e.statusOf(rule.ID); s != contracts.RuleDraft || len(e.auditor.Events()) != 1 {
		t.Fatalf("unverified changed the rule: %s, %d events", s, len(e.auditor.Events()))
	}

	e.kyc.set(u, true)
	e.clock.Advance(time.Minute)
	got, r := e.act(u, rule.ID, "activate")
	if r.status != http.StatusOK || got.Status != contracts.RuleActive || *got.Destination.Name != "Rent" ||
		!got.UpdatedAt.Equal(start.Add(time.Minute)) {
		t.Fatalf("verified: %d %s %+v", r.status, r.code, got)
	}
	ev := e.auditor.Events()[1]
	if ev.Action != "rule.activated" || ev.EntityID != rule.ID || ev.ActorID != u || ev.Metadata["from"] != "draft" || ev.Metadata["to"] != "active" {
		t.Errorf("audit %+v", ev)
	}
	active, err := e.svc.ActiveRules(t.Context(), u)
	if err != nil || len(active) != 1 || active[0].ID != rule.ID {
		t.Errorf("active rules: %+v %v", active, err)
	}

	// Again: nothing changes.
	if got, r := e.act(u, rule.ID, "activate"); r.status != http.StatusOK || got.Status != contracts.RuleActive || len(e.auditor.Events()) != 2 {
		t.Errorf("activate twice: %d, %d events", r.status, len(e.auditor.Events()))
	}
}

func TestPauseAndResume(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	e.kyc.set(u, true)
	rule, _ := e.create(u, fixed(contracts.RuleToBeneficiary, e.add(e.benefs, u, "Mum"), 100, 1))
	e.act(u, rule.ID, "activate")

	if got, r := e.act(u, rule.ID, "pause"); r.status != http.StatusOK || got.Status != contracts.RulePaused {
		t.Fatalf("pause: %d %s", r.status, r.code)
	}
	// Paused rules never run.
	if active, err := e.svc.ActiveRules(t.Context(), u); err != nil || len(active) != 0 {
		t.Errorf("paused rule still active: %+v %v", active, err)
	}
	if _, r := e.act(u, rule.ID, "pause"); r.status != http.StatusOK || len(e.auditor.Events()) != 3 {
		t.Errorf("pause twice: %d, %d events", r.status, len(e.auditor.Events()))
	}

	// Resuming takes the same checks as activating.
	e.kyc.set(u, false)
	if _, r := e.act(u, rule.ID, "resume"); r.status != http.StatusForbidden || r.code != "kyc_required" || e.statusOf(rule.ID) != contracts.RulePaused {
		t.Errorf("resume unverified: %d %s", r.status, r.code)
	}
	e.kyc.set(u, true)
	got, r := e.act(u, rule.ID, "resume")
	if r.status != http.StatusOK || got.Status != contracts.RuleActive {
		t.Fatalf("resume: %d %s", r.status, r.code)
	}
	var actions []string
	for _, ev := range e.auditor.Events() {
		actions = append(actions, ev.Action+":"+ev.Metadata["from"]+">"+ev.Metadata["to"])
	}
	want := []string{"rule.created:>", "rule.activated:draft>active", "rule.paused:active>paused", "rule.resumed:paused>active"}
	if strings.Join(actions, " ") != strings.Join(want, " ") {
		t.Errorf("audit trail %v", actions)
	}

	// Pausing doesn't need verification: a user can always stop a rule.
	e.kyc.set(u, false)
	if _, r := e.act(u, rule.ID, "pause"); r.status != http.StatusOK {
		t.Errorf("pause unverified: %d %s", r.status, r.code)
	}
}

func TestMovesRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	e.kyc.set(u, true)
	e.kyc.set(other, true)
	draft, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "A"), 100, 1))
	paused, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "B"), 100, 1))
	e.setStatus(contracts.RulePaused, paused.ID)
	gone := e.add(e.wallets, u, "C")
	orphan, _ := e.create(u, fixed(contracts.RuleToWallet, gone, 100, 1))
	e.remove(e.wallets, gone)

	tests := []struct {
		name   string
		user   uuid.UUID
		id     string
		action string
		status int
		code   string
	}{
		{"pause a draft", u, draft.ID.String(), "pause", http.StatusConflict, "rule_status_conflict"},
		{"resume a draft", u, draft.ID.String(), "resume", http.StatusConflict, "rule_status_conflict"},
		{"activate a paused rule", u, paused.ID.String(), "activate", http.StatusConflict, "rule_status_conflict"},
		{"activate with the wallet deleted", u, orphan.ID.String(), "activate", http.StatusUnprocessableEntity, "rule_destination_deleted"},
		{"someone else's rule", other, draft.ID.String(), "activate", http.StatusNotFound, "rule_not_found"},
		{"missing rule", u, uuid.NewString(), "pause", http.StatusNotFound, "rule_not_found"},
		{"bad id", u, "nope", "resume", http.StatusNotFound, "rule_not_found"},
	}
	for _, tt := range tests {
		r := e.do(http.MethodPost, "/v1/rules/"+tt.id+"/"+tt.action, tt.user, nil)
		if r.status != tt.status || r.code != tt.code {
			t.Errorf("%s: %d %s, want %d %s", tt.name, r.status, r.code, tt.status, tt.code)
		}
	}
	if e.statusOf(draft.ID) != contracts.RuleDraft || e.statusOf(paused.ID) != contracts.RulePaused || e.statusOf(orphan.ID) != contracts.RuleDraft {
		t.Error("a refused move changed a rule")
	}
	if n := len(e.auditor.Events()); n != 3 {
		t.Errorf("audit events = %d, want the 3 creates", n)
	}
}

func TestConcurrentActivationsAuditOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := uuid.Must(uuid.NewV7())
	e.kyc.set(u, true)
	e.kyc.delay = 50 * time.Millisecond
	rule, _ := e.create(u, fixed(contracts.RuleToWallet, e.add(e.wallets, u, "A"), 100, 1))
	const n = 8
	statuses := make(chan int, n)
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			_, r := e.act(u, rule.ID, "activate")
			statuses <- r.status
		})
	}
	wg.Wait()
	close(statuses)
	for s := range statuses {
		if s != http.StatusOK {
			t.Errorf("status %d", s)
		}
	}
	activations := 0
	for _, ev := range e.auditor.Events() {
		if ev.Action == "rule.activated" {
			activations++
		}
	}
	if activations != 1 {
		t.Errorf("%d activations audited, want 1", activations)
	}
}

func TestDeleteKeepsHistory(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	e.kyc.set(u, true)
	w := e.add(e.wallets, u, "Rent")
	rule, _ := e.create(u, percent(contracts.RuleToWallet, w, 8000, 1))
	e.act(u, rule.ID, "activate")
	path := "/v1/rules/" + rule.ID.String()

	if r := e.do(http.MethodDelete, path, other, nil); r.status != http.StatusNotFound || r.code != "rule_not_found" {
		t.Fatalf("someone else: %d %s", r.status, r.code)
	}
	e.clock.Advance(time.Minute)
	if r := e.do(http.MethodDelete, path, u, nil); r.status != http.StatusNoContent || len(r.raw) != 0 {
		t.Fatalf("delete: %d %s", r.status, r.code)
	}

	// Gone from every view, and it no longer runs.
	if r := e.do(http.MethodGet, path, u, nil); r.status != http.StatusNotFound {
		t.Errorf("get after delete: %d", r.status)
	}
	if ids := e.listIDs(u, ""); len(ids) != 0 {
		t.Errorf("listed after delete: %v", ids)
	}
	if active, err := e.svc.ActiveRules(t.Context(), u); err != nil || len(active) != 0 {
		t.Errorf("still active: %+v %v", active, err)
	}
	for _, action := range []string{"activate", "pause", "resume"} {
		if _, r := e.act(u, rule.ID, action); r.status != http.StatusNotFound {
			t.Errorf("%s after delete: %d", action, r.status)
		}
	}
	if r := e.do(http.MethodDelete, path, u, nil); r.status != http.StatusNotFound {
		t.Errorf("delete twice: %d", r.status)
	}

	// History survives: the row is kept as it was, with when it went.
	var status contracts.RuleStatus
	var bp int
	var deletedAt time.Time
	if err := e.pool.QueryRow(t.Context(), `SELECT status, basis_points, deleted_at FROM rules.split_rules WHERE id = $1`,
		rule.ID).Scan(&status, &bp, &deletedAt); err != nil {
		t.Fatal(err)
	}
	if status != contracts.RuleActive || bp != 8000 || !deletedAt.Equal(start.Add(time.Minute)) {
		t.Errorf("kept row: %s %d %v", status, bp, deletedAt)
	}
	events := e.auditor.Events()
	last := events[len(events)-1]
	if last.Action != "rule.deleted" || last.EntityID != rule.ID || last.Metadata["status"] != "active" {
		t.Errorf("audit %+v", last)
	}

	// The wallet can take a new rule, and the deleted one's share is free.
	if _, r := e.create(u, percent(contracts.RuleToWallet, w, 8000, 2)); r.status != http.StatusCreated {
		t.Errorf("new rule for the wallet: %d %s", r.status, r.code)
	}
}
