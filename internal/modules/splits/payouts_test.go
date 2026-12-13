package splits

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestRunQueuesEachHeldPayout(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(10_000)
	in := e.income(u, 10_000)
	mum, dad, gran := e.beneficiary(u, "Mum"), e.beneficiary(u, "Dad"), e.beneficiary(u, "Gran")
	e.dests.mu.Lock()
	b := e.dests.benefs[dad]
	b.Narration = "Upkeep"
	e.dests.benefs[dad] = b
	e.dests.mu.Unlock()
	e.rule(u, "Mum", contracts.RuleToBeneficiary, mum, contracts.RuleFixed, 3_000, 1)
	e.rule(u, "Dad", contracts.RuleToBeneficiary, dad, contracts.RulePercentage, 5000, 2)
	// Gran's 3,000 doesn't fit in the 2,000 left: no payout.
	e.rule(u, "Gran", contracts.RuleToBeneficiary, gran, contracts.RuleFixed, 3_000, 3)

	r, err := e.svc.Run(t.Context(), u.id, in, TriggerAutomatic)
	if err != nil {
		t.Fatal(err)
	}
	want := []contracts.PayoutRequest{
		{UserID: u.id, RunID: r.ID, ItemID: r.Items[0].ID, BeneficiaryID: mum, RecipientCode: "RCP_Mum", Amount: 3_000, Reason: "Salary split"},
		{UserID: u.id, RunID: r.ID, ItemID: r.Items[1].ID, BeneficiaryID: dad, RecipientCode: "RCP_Dad", Amount: 5_000, Reason: "Upkeep"},
	}
	if got := e.payouts.queued(); !slices.Equal(got, want) {
		t.Errorf("queued %+v", got)
	}
	// A repeat run returns the first and queues nothing more.
	if _, err := e.svc.Run(t.Context(), u.id, in, TriggerAutomatic); err != nil || len(e.payouts.queued()) != 2 {
		t.Errorf("repeat run: %v, %d queued", err, len(e.payouts.queued()))
	}
}

func TestPayoutFailedReturnsTheMoney(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// withWallet adds a 2,000 wallet rule after the beneficiaries.
		withWallet bool
		fail       []int // items that fail, by position
		want       RunStatus
	}{
		{"one of two beneficiaries fails", false, []int{1}, RunPending},
		{"both beneficiaries fail", false, []int{1, 2}, RunFailed},
		{"a wallet was paid", true, []int{1, 2}, RunPartiallyCompleted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			u := e.user(10_000)
			in := e.income(u, 10_000)
			e.rule(u, "Mum", contracts.RuleToBeneficiary, e.beneficiary(u, "Mum"), contracts.RuleFixed, 3_000, 1)
			e.rule(u, "Dad", contracts.RuleToBeneficiary, e.beneficiary(u, "Dad"), contracts.RuleFixed, 1_000, 2)
			if tt.withWallet {
				w, _ := e.wallet(u, "Rent")
				e.rule(u, "Rent", contracts.RuleToWallet, w, contracts.RuleFixed, 2_000, 3)
			}
			r, err := e.svc.Run(t.Context(), u.id, in, TriggerAutomatic)
			if err != nil {
				t.Fatal(err)
			}
			hold, _ := e.svc.store.holdAccount(t.Context(), u.id)
			salary := e.ledger.balance(u.salary)

			var returned int64
			for _, pos := range tt.fail {
				it := r.Items[pos-1]
				returned += it.Actual
				if err := e.svc.PayoutFailed(t.Context(), it.ID, contracts.PayoutRejected); err != nil {
					t.Fatal(err)
				}
				// Settling the same failure again changes nothing.
				if err := e.svc.PayoutFailed(t.Context(), it.ID, contracts.PayoutDailyLimit); err != nil {
					t.Fatal(err)
				}
			}
			if got := e.ledger.balance(u.salary); got != salary+returned {
				t.Errorf("salary %d, want %d", got, salary+returned)
			}
			if got := e.ledger.balance(hold); got != r.ToBeneficiaries-returned {
				t.Errorf("hold %d, want %d", got, r.ToBeneficiaries-returned)
			}
			if got := e.ledger.count(); got != 1+len(tt.fail) {
				t.Errorf("%d journals", got)
			}
			got := e.stored(in)
			if got.Status != tt.want || got.ToBeneficiaries != r.ToBeneficiaries-returned || got.Remainder != r.Remainder+returned ||
				got.ToWallets != r.ToWallets || got.JournalID == nil || *got.JournalID != *r.JournalID {
				t.Errorf("run %+v", got)
			}
			for _, pos := range tt.fail {
				it := got.Items[pos-1]
				if it.Status != ItemFailed || it.Actual != 0 || it.FailureReason == nil || *it.FailureReason != contracts.PayoutRejected {
					t.Errorf("item %d: %+v", pos, it)
				}
				j := e.ledger.journals["payout-failed:"+it.ID.String()]
				if j.Kind != "payout_release" || j.Metadata["reason"] != "rejected" || j.Metadata["run_id"] != r.ID.String() {
					t.Errorf("journal %+v", j)
				}
			}
		})
	}
}

func TestPayoutFailedRefusesWhatIsNotPending(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(10_000)
	in := e.income(u, 10_000)
	w, _ := e.wallet(u, "Rent")
	e.rule(u, "Rent", contracts.RuleToWallet, w, contracts.RuleFixed, 2_000, 1)
	r, err := e.svc.Run(t.Context(), u.id, in, TriggerAutomatic)
	if err != nil {
		t.Fatal(err)
	}
	for name, item := range map[string]uuid.UUID{"a paid wallet": r.Items[0].ID, "no such item": uuid.Must(uuid.NewV7())} {
		if err := e.svc.PayoutFailed(t.Context(), item, contracts.PayoutRejected); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if got := e.stored(in); got.Status != RunSuccessful || got.Items[0].Status != ItemSuccessful || e.ledger.count() != 1 {
		t.Errorf("run %+v", got)
	}
}
