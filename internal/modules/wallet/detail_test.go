package wallet

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestProgress(t *testing.T) {
	t.Parallel()
	const maxKobo = 1_000_000_000_000_000
	tests := []struct {
		name             string
		balance, target  int64
		bps, remaining   int64
		reached, missing bool
	}{
		{"no target", 500, 0, 0, 0, false, true},
		{"empty wallet", 0, 1000, 0, 1000, false, false},
		{"quarter", 250, 1000, 2500, 750, false, false},
		{"a third rounds down", 1, 3, 3333, 2, false, false},
		{"two thirds rounds down", 2, 3, 6666, 1, false, false},
		{"one kobo short", 999_999, 1_000_000, 9999, 1, false, false},
		{"exactly reached", 1000, 1000, fullProgress, 0, true, false},
		{"past the target caps at 100%", 5000, 1000, fullProgress, 0, true, false},
		{"tiny share rounds to zero", 1, 1_000_000, 0, 999_999, false, false},
		{"largest amounts don't overflow", maxKobo - 1, maxKobo, 9999, 1, false, false},
		{"largest amounts, half", maxKobo / 2, maxKobo, 5000, maxKobo / 2, false, false},
	}
	for _, tt := range tests {
		got := progress(tt.balance, tt.target)
		if tt.missing {
			if got != nil {
				t.Errorf("%s: %+v, want none", tt.name, got)
			}
			continue
		}
		want := contracts.TargetProgress{ProgressBps: tt.bps, Remaining: tt.remaining, Reached: tt.reached}
		if got == nil || *got != want {
			t.Errorf("%s: progress(%d, %d) = %+v, want %+v", tt.name, tt.balance, tt.target, got, want)
		}
	}
}

type pendingFunc func() (int64, error)

func (f pendingFunc) PendingForWallet(context.Context, uuid.UUID, uuid.UUID) (int64, error) {
	return f()
}

type ruleFunc func() (*contracts.WalletRuleRef, error)

func (f ruleFunc) RuleForWallet(context.Context, uuid.UUID, uuid.UUID) (*contracts.WalletRuleRef, error) {
	return f()
}

func TestDetail(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ada := user()
	target := int64(10_000)
	w, err := e.svc.Create(t.Context(), ada, contracts.CreateWalletRequest{Name: "Rent", Category: "rent", TargetAmount: &target})
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.svc.Detail(t.Context(), ada, w.ID)
	if err != nil || d.Balance != 0 || d.TotalAllocated != 0 || d.TotalReturned != 0 || d.PendingAmount != 0 ||
		d.SplitRule != nil || len(d.RecentActivity) != 0 || d.TargetProgress == nil || d.TargetProgress.Remaining != target {
		t.Fatalf("new wallet: %+v, %v", d, err)
	}

	acct := w.LedgerAccountID
	e.ledger.post(acct, 4000, "split_allocation", "December salary split")
	e.ledger.post(acct, 3000, "split_allocation", "Run now")
	e.ledger.post(acct, -1500, "wallet_withdrawal", "Back to salary account")
	e.ledger.post(acct, -3000, "reversal", "Run now reversed")
	e.ledger.post(acct, 500, "reversal", "Withdrawal reversed")
	d, err = e.svc.Detail(t.Context(), ada, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Balance != 3000 || d.TotalAllocated != 4000 || d.TotalReturned != 1000 {
		t.Errorf("totals: balance %d allocated %d returned %d", d.Balance, d.TotalAllocated, d.TotalReturned)
	}
	if d.Balance != d.TotalAllocated-d.TotalReturned {
		t.Errorf("balance %d is not allocated minus returned", d.Balance)
	}
	if *d.TargetProgress != (contracts.TargetProgress{ProgressBps: 3000, Remaining: 7000}) {
		t.Errorf("progress: %+v", d.TargetProgress)
	}
	if len(d.RecentActivity) != 5 || d.RecentActivity[0].Amount != 500 || d.RecentActivity[0].Kind != "reversal" ||
		d.RecentActivity[4].Description != "December salary split" || d.RecentActivity[0].BalanceAfter != 3000 {
		t.Errorf("activity: %+v", d.RecentActivity)
	}

	rule := &contracts.WalletRuleRef{ID: uuid.Must(uuid.NewV7()), Name: "Salary split"}
	e.m.AddPendingSource(pendingFunc(func() (int64, error) { return 200, nil }))
	e.m.AddPendingSource(pendingFunc(func() (int64, error) { return 50, nil }))
	e.m.SetRuleSource(ruleFunc(func() (*contracts.WalletRuleRef, error) { return rule, nil }))
	if d, err = e.svc.Detail(t.Context(), ada, w.ID); err != nil || d.PendingAmount != 250 || d.SplitRule != rule {
		t.Errorf("sources: %+v, %v", d, err)
	}
	boom := errors.New("boom")
	e.m.AddPendingSource(pendingFunc(func() (int64, error) { return 0, boom }))
	if _, err := e.svc.Detail(t.Context(), ada, w.ID); !errors.Is(err, boom) {
		t.Errorf("a failing source: %v", err)
	}
	if _, err := e.svc.Detail(t.Context(), user(), w.ID); !errors.Is(err, contracts.ErrWalletNotFound) {
		t.Errorf("another user: %v", err)
	}
}

func TestNoTargetMeansNoProgress(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ada := user()
	w := e.create(ada, "Travel")
	e.ledger.post(w.LedgerAccountID, 900, "split_allocation", "")
	rec := e.send(ada, http.MethodGet, "/v1/wallets/"+w.ID.String(), "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"target_progress":null`) ||
		!strings.Contains(rec.Body.String(), `"split_rule":null`) || !strings.Contains(rec.Body.String(), `"balance":900`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestActivityPages(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ada := user()
	w := e.create(ada, "Rent")
	other := e.create(ada, "Bills")
	for range 25 {
		e.ledger.post(w.LedgerAccountID, 10, "split_allocation", "")
		e.ledger.post(other.LedgerAccountID, 1, "split_allocation", "")
	}
	type page struct {
		Data contracts.WalletActivityResponse `json:"data"`
	}
	get := func(query string) page {
		t.Helper()
		rec := e.send(ada, http.MethodGet, "/v1/wallets/"+w.ID.String()+"/activity"+query, "")
		var p page
		if err := json.Unmarshal(rec.Body.Bytes(), &p); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("%s: %d %s", query, rec.Code, rec.Body)
		}
		return p
	}
	first := get("")
	if len(first.Data.Activity) != 20 || first.Data.NextBefore == nil || first.Data.Activity[0].BalanceAfter != 250 {
		t.Fatalf("first page: %d items, next %v", len(first.Data.Activity), first.Data.NextBefore)
	}
	second := get("?before=" + first.Data.NextBefore.String())
	if len(second.Data.Activity) != 5 || second.Data.NextBefore != nil || second.Data.Activity[4].BalanceAfter != 10 {
		t.Errorf("last page: %+v", second.Data)
	}
	seen := map[uuid.UUID]bool{}
	for _, a := range append(first.Data.Activity, second.Data.Activity...) {
		if seen[a.ID] || a.Amount != 10 {
			t.Errorf("entry %v repeated or from another wallet", a)
		}
		seen[a.ID] = true
	}
	if exact := get("?limit=25"); len(exact.Data.Activity) != 25 || exact.Data.NextBefore != nil {
		t.Errorf("a page that ends exactly: %d, next %v", len(exact.Data.Activity), exact.Data.NextBefore)
	}
	for _, q := range []string{"?limit=0", "?limit=101", "?limit=ten", "?before=nope"} {
		rec := e.send(ada, http.MethodGet, "/v1/wallets/"+w.ID.String()+"/activity"+q, "")
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"invalid_input"`) {
			t.Errorf("%s: %d %s", q, rec.Code, rec.Body)
		}
	}
	if rec := e.send(user(), http.MethodGet, "/v1/wallets/"+w.ID.String()+"/activity", ""); rec.Code != http.StatusNotFound {
		t.Errorf("another user's activity: %d", rec.Code)
	}
}
