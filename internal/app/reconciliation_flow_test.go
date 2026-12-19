package app

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// Reconciliation on the real ledger: a healthy ledger after real postings
// is clean; a cached balance changed behind the ledger's back is found,
// shown to admins, audited, and cleared once put right.
func TestReconciliationFindsLedgerDrift(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	// The worker's first scheduled run starts with the app.
	f.waitFor(`SELECT count(*) = 1 FROM reconciliation.runs WHERE status = 'clean' AND trigger = 'scheduled'`)
	admin := f.adminToken("grace.reconcile@paysplit.test")
	tok, customer := f.splitUser("ada.reconcile@example.com")
	f.payIn(customer, "T-reconcile-1", 10_000_000, "")
	f.waitFor(`SELECT count(*) = 1 FROM reporting.transactions WHERE type = 'wallet_allocation'`)

	run := func() contracts.ReconciliationRunResponse {
		t.Helper()
		var r contracts.ReconciliationRunResponse
		_ = json.Unmarshal(f.must(http.StatusCreated, http.MethodPost, "/v1/admin/reconciliation/run", admin, nil), &r)
		return r
	}
	if r := run(); r.Status != "clean" || r.Trigger != "manual" {
		t.Fatalf("after real postings: %+v", r)
	}

	var wallet string
	f.scan(`SELECT w.ledger_account_id::text FROM wallet.wallets w JOIN auth.users u ON u.id = w.user_id
		WHERE u.email = 'ada.reconcile@example.com'`, nil, &wallet)
	f.exec(`UPDATE ledger.accounts SET balance = balance + 1 WHERE id = $1`, wallet)
	if r := run(); r.Status != "findings" || r.Found != 1 || r.New != 1 {
		t.Fatalf("after drift: %+v", r)
	}
	var o contracts.ReconciliationResponse
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodGet, "/v1/admin/reconciliation", admin, nil), &o)
	if len(o.OpenFindings) != 1 || o.OpenFindings[0].Kind != contracts.FindingBalanceDrift ||
		o.OpenFindings[0].EntityID.String() != wallet || o.OpenFindings[0].Expected != 3_000_000 || o.OpenFindings[0].Actual != 3_000_001 {
		t.Errorf("open findings %+v", o.OpenFindings)
	}
	f.must(http.StatusForbidden, http.MethodGet, "/v1/admin/reconciliation", tok, nil)

	f.exec(`UPDATE ledger.accounts SET balance = balance - 1 WHERE id = $1`, wallet)
	if r := run(); r.Status != "clean" || r.Cleared != 1 {
		t.Errorf("after the fix: %+v", r)
	}
	for _, action := range []string{"reconciliation.mismatch_found", "reconciliation.mismatch_cleared"} {
		var n int
		f.scan(`SELECT count(*) FROM audit.audit_logs WHERE action = $1 AND actor_type = 'admin'
			AND metadata->>'entity_id' = $2 AND request_id IS NOT NULL`, []any{action, wallet}, &n)
		if n != 1 {
			t.Errorf("%s audited %d times", action, n)
		}
	}
}
