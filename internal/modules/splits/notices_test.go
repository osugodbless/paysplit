package splits

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestRunNotices(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(10_000_000)
	in := e.income(u, 10_000_000)
	rent, _ := e.wallet(u, "Rent")
	car, _ := e.wallet(u, "Car")
	e.rule(u, "Rent", contracts.RuleToWallet, rent, contracts.RuleFixed, 6_000_000, 1)
	e.rule(u, "Mum", contracts.RuleToBeneficiary, e.beneficiary(u, "Mum"), contracts.RulePercentage, 2000, 2)
	e.rule(u, "Holiday", contracts.RuleToWallet, rent, contracts.RuleFixed, 3_000_000, 3)
	e.rule(u, "Car", contracts.RuleToWallet, car, contracts.RuleFixed, 2_500_000, 4)
	r, err := e.svc.Run(t.Context(), u.id, in, TriggerAutomatic)
	if err != nil {
		t.Fatal(err)
	}
	got := e.notes.of(u.id)
	if len(got) != 2 {
		t.Fatalf("notices %v, want split executed and insufficient funds", types(got))
	}
	want := []contracts.Notification{
		{UserID: u.id, Type: contracts.NotifySplitExecuted, EventKey: r.ID.String(), Data: map[string]string{
			"base_kobo": "10000000", "allocated_kobo": "8000000", "remainder_kobo": "2000000", "pending": "1"}},
		{UserID: u.id, Type: contracts.NotifySplitInsufficientFunds, EventKey: r.ID.String(), Data: map[string]string{
			"base_kobo": "10000000", "rules": "Holiday, Car"}},
	}
	for i := range want {
		if got[i].Type != want[i].Type || got[i].EventKey != want[i].EventKey || !maps.Equal(got[i].Data, want[i].Data) {
			t.Errorf("notice %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestRunWithEnoughForEveryRuleSendsOneNotice(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(10_000)
	in := e.income(u, 10_000)
	w, _ := e.wallet(u, "Rent")
	e.rule(u, "Rent", contracts.RuleToWallet, w, contracts.RuleFixed, 10_000, 1)
	if _, err := e.svc.Run(t.Context(), u.id, in, TriggerAutomatic); err != nil {
		t.Fatal(err)
	}
	got := e.notes.of(u.id)
	if len(got) != 1 || got[0].Type != contracts.NotifySplitExecuted || got[0].Data["pending"] != "0" ||
		got[0].Data["remainder_kobo"] != "0" {
		t.Errorf("notices %+v", got)
	}
}

func TestPayoutNoticesSayWhatAndWhy(t *testing.T) {
	t.Parallel()
	e, u, _, r := settled(t)
	mum := r.Items[0].ID
	if err := e.svc.PayoutSucceeded(t.Context(), mum); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.PayoutReversed(t.Context(), mum); err != nil {
		t.Fatal(err)
	}
	got := e.notes.of(u.id)[1:]
	want := []map[string]string{
		{"amount_kobo": "3000", "recipient": "Mum"},
		{"amount_kobo": "3000", "recipient": "Mum", "reason": "the bank reversed it"},
	}
	if len(got) != len(want) {
		t.Fatalf("notices %v", types(got))
	}
	for i := range want {
		if got[i].EventKey != mum.String() || !maps.Equal(got[i].Data, want[i]) {
			t.Errorf("notice %d = %+v, want %v", i, got[i], want[i])
		}
	}
}

func TestEveryPayoutFailureIsWorded(t *testing.T) {
	t.Parallel()
	for _, reason := range []contracts.PayoutFailure{contracts.PayoutKYCRequired, contracts.PayoutTransactionLimit,
		contracts.PayoutDailyLimit, contracts.PayoutRejected, contracts.PayoutProviderFailed, contracts.PayoutReversed,
		contracts.PayoutNotSent} {
		if failureText[reason] == "" {
			t.Errorf("%s has no wording", reason)
		}
	}
	if n := len(failureText); n != 7 {
		t.Errorf("%d worded failures, want 7", n)
	}
}

// A notice that can't be recorded undoes the split or payout it reports,
// so the user is never left without one. The in-memory ledger and incomes
// don't roll back, so only the stored run and item are checked.
func TestNoticeFailureUndoesTheChange(t *testing.T) {
	t.Parallel()
	down := errors.New("notify down")
	t.Run("run", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		u := e.user(10_000)
		in := e.income(u, 10_000)
		e.rule(u, "Mum", contracts.RuleToBeneficiary, e.beneficiary(u, "Mum"), contracts.RuleFixed, 3_000, 1)
		e.notes.err = down
		if _, err := e.svc.Run(t.Context(), u.id, in, TriggerAutomatic); !errors.Is(err, down) {
			t.Fatalf("run err = %v, want %v", err, down)
		}
		if e.stored(in) != nil || e.count("runs") != 0 {
			t.Error("the run was kept without its notice")
		}
	})
	t.Run("payout", func(t *testing.T) {
		t.Parallel()
		e, u, in, r := settled(t)
		e.notes.err = down
		if err := e.svc.PayoutFailed(t.Context(), r.Items[0].ID, contracts.PayoutRejected); !errors.Is(err, down) {
			t.Fatalf("payout failed err = %v, want %v", err, down)
		}
		if it := e.stored(in).Items[0]; it.Status != ItemPending {
			t.Errorf("item is %s, want it still pending", it.Status)
		}
		if !slices.Equal(types(e.notes.of(u.id)), []contracts.NotificationType{contracts.NotifySplitExecuted}) {
			t.Errorf("notices %v", types(e.notes.of(u.id)))
		}
	})
}
