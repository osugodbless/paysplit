package beneficiary

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

type ruleSource func() (*contracts.RuleRef, error)

func (f ruleSource) RuleForBeneficiary(context.Context, uuid.UUID, uuid.UUID) (*contracts.RuleRef, error) {
	return f()
}

type transferSource func(limit int) ([]contracts.BeneficiaryTransfer, error)

func (f transferSource) RecentTransfers(_ context.Context, _, _ uuid.UUID, limit int) ([]contracts.BeneficiaryTransfer, error) {
	return f(limit)
}

func TestDetailBeforeRulesAndTransfersExist(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	p := user()
	b := e.create(p, ada("Mum"))
	rec := e.send(p, http.MethodGet, "/v1/beneficiaries/"+b.ID.String(), "")
	var body struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	want := map[string]string{"split_rule": "null", "recent_transfers": "[]", "account_number": `"******6789"`,
		"account_name": `"ADA LOVELACE"`, "bank_name": `"Access Bank"`, "category": `"family"`}
	for k, v := range want {
		if string(body.Data[k]) != v {
			t.Errorf("%s = %s, want %s", k, body.Data[k], v)
		}
	}
	if _, ok := body.Data["created_at"]; !ok {
		t.Error("no date added")
	}
	for _, field := range []string{"balance", "target_amount", "target_progress", "total_allocated"} {
		if _, ok := body.Data[field]; ok {
			t.Errorf("a beneficiary shows a wallet field: %s", field)
		}
	}
}

func TestDetailSources(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	p := user()
	b := e.create(p, ada("Mum"))
	rule := &contracts.RuleRef{ID: uuid.Must(uuid.NewV7()), Name: "Salary split"}
	e.m.SetRuleSource(ruleSource(func() (*contracts.RuleRef, error) { return rule, nil }))
	var asked int
	e.m.SetTransferSource(transferSource(func(limit int) ([]contracts.BeneficiaryTransfer, error) {
		asked = limit
		out := make([]contracts.BeneficiaryTransfer, limit+3) // a source that ignores the limit
		for i := range out {
			out[i] = contracts.BeneficiaryTransfer{ID: uuid.Must(uuid.NewV7()), Amount: int64(1000 * (i + 1)), Status: "success",
				CreatedAt: start.Add(-time.Duration(i) * time.Hour)}
		}
		return out, nil
	}))
	d, err := e.svc.Detail(t.Context(), p, b.ID)
	if err != nil || d.SplitRule != rule || len(d.RecentTransfers) != recentTransfers || asked != recentTransfers || d.RecentTransfers[0].Amount != 1000 {
		t.Fatalf("detail: rule %v, %d transfers (asked %d), %v", d.SplitRule, len(d.RecentTransfers), asked, err)
	}
	boom := errors.New("boom")
	e.m.SetTransferSource(transferSource(func(int) ([]contracts.BeneficiaryTransfer, error) { return nil, boom }))
	if _, err := e.svc.Detail(t.Context(), p, b.ID); !errors.Is(err, boom) {
		t.Errorf("failing source: %v", err)
	}
	if _, err := e.svc.Detail(t.Context(), user(), b.ID); !errors.Is(err, contracts.ErrBeneficiaryNotFound) {
		t.Errorf("another user: %v", err)
	}
}
