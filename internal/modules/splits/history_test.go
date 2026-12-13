package splits

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestHistoryPages(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(1_000_000)
	w, _ := e.wallet(u, "Rent")
	e.rule(u, "Rent", contracts.RuleToWallet, w, contracts.RuleFixed, 1_000, 1)
	e.rule(u, "Mum", contracts.RuleToBeneficiary, e.beneficiary(u, "Mum"), contracts.RuleFixed, 2_000, 2)
	e.rule(u, "Big", contracts.RuleToWallet, w, contracts.RuleFixed, 900_000, 3)
	var runs []uuid.UUID
	for i := range 5 {
		e.clock.Advance(time.Minute)
		r, err := e.svc.Run(t.Context(), u.id, e.income(u, int64(10_000+i)), TriggerAutomatic)
		if err != nil {
			t.Fatal(err)
		}
		runs = append(runs, r.ID)
	}
	other := e.user(1_000)
	ow, _ := e.wallet(other, "W")
	e.rule(other, "W", contracts.RuleToWallet, ow, contracts.RuleFixed, 100, 1)
	if _, err := e.svc.Run(t.Context(), other.id, e.income(other, 500), TriggerAutomatic); err != nil {
		t.Fatal(err)
	}

	var got []uuid.UUID
	var before *uuid.UUID
	for page := 0; ; page++ {
		out, err := e.svc.History(t.Context(), u.id, before, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range out.Runs {
			got = append(got, r.ID)
			if r.Counts != (contracts.SplitItemCounts{Successful: 1, Pending: 1, Skipped: 1}) || r.ToWallets != 1_000 ||
				r.ToBeneficiaries != 2_000 || r.Remainder != r.Base-3_000 || r.Trigger != "automatic" || r.Status != "pending" {
				t.Errorf("run %+v", r)
			}
		}
		if out.NextBefore == nil {
			if page != 2 || len(out.Runs) != 1 {
				t.Errorf("last page %d has %d runs", page, len(out.Runs))
			}
			break
		}
		before = out.NextBefore
	}
	want := []uuid.UUID{runs[4], runs[3], runs[2], runs[1], runs[0]}
	if len(got) != len(want) {
		t.Fatalf("got %d runs", len(got))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("run %d is %s, want %s", i, got[i], want[i])
		}
	}

	if out, err := e.svc.History(t.Context(), u.id, nil, 5); err != nil || len(out.Runs) != 5 || out.NextBefore != nil {
		t.Errorf("exact page: %d runs, next %v, %v", len(out.Runs), out.NextBefore, err)
	}
	// Another user's run as the cursor shows nothing.
	if out, err := e.svc.History(t.Context(), other.id, &runs[2], 10); err != nil || len(out.Runs) != 0 {
		t.Errorf("foreign cursor: %+v %v", out, err)
	}
	if out, err := e.svc.History(t.Context(), e.user(0).id, nil, 10); err != nil || out.Runs == nil || len(out.Runs) != 0 {
		t.Errorf("no history: %+v %v", out, err)
	}
}

func TestDetailKeepsTheRunAsItRan(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(100_000)
	w, _ := e.wallet(u, "Rent")
	mum := e.beneficiary(u, "Mum")
	e.rule(u, "Rent", contracts.RuleToWallet, w, contracts.RulePercentage, 3_000, 1)
	e.rule(u, "Mum", contracts.RuleToBeneficiary, mum, contracts.RuleFixed, 2_000, 2)
	e.rule(u, "Dad", contracts.RuleToBeneficiary, e.beneficiary(u, "Dad"), contracts.RuleFixed, 90_000, 3)
	in := e.income(u, 10_000)
	r, err := e.svc.Run(t.Context(), u.id, in, TriggerAutomatic)
	if err != nil {
		t.Fatal(err)
	}
	// Rules and destinations change or go after the split.
	e.rules.mu.Lock()
	delete(e.rules.by, u.id)
	e.rules.mu.Unlock()
	e.dests.mu.Lock()
	delete(e.dests.wallets, w)
	delete(e.dests.benefs, mum)
	e.dests.mu.Unlock()

	got, err := e.svc.Detail(t.Context(), u.id, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != r.ID || got.IncomeID != in || len(got.Items) != 3 || got.Counts != (contracts.SplitItemCounts{Successful: 1, Pending: 1, Skipped: 1}) {
		t.Fatalf("detail %+v", got)
	}
	rent, m, dad := got.Items[0], got.Items[1], got.Items[2]
	if rent.RuleName != "Rent" || rent.DestinationName != "Rent" || rent.Method != contracts.RulePercentage || *rent.BasisPoints != 3_000 ||
		rent.Amount != nil || rent.Priority != 1 || rent.Requested != 3_000 || rent.Actual != 3_000 || rent.Status != "successful" ||
		rent.Transfer != nil {
		t.Errorf("rent %+v", rent)
	}
	if m.DestinationName != "Mum" || *m.Amount != 2_000 || m.Priority != 2 || m.Status != "pending" || m.Transfer == nil ||
		m.Transfer.Status != "queued" || m.Transfer.Attempt != 1 {
		t.Errorf("mum %+v", m)
	}
	if dad.Status != "skipped" || *dad.SkipReason != "insufficient_funds" || dad.Actual != 0 || dad.Requested != 90_000 ||
		dad.Available != 5_000 || dad.Transfer != nil {
		t.Errorf("dad %+v", dad)
	}

	stranger := e.user(0)
	for _, tt := range []struct {
		name     string
		user, id uuid.UUID
	}{{"someone else's", stranger.id, r.ID}, {"unknown", u.id, uuid.Must(uuid.NewV7())}} {
		if _, err := e.svc.Detail(t.Context(), tt.user, tt.id); !errors.Is(err, contracts.ErrSplitRunNotFound) {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
}
