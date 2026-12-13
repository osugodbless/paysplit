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
		{UserID: u.id, RunID: r.ID, ItemID: r.Items[0].ID, BeneficiaryID: mum, BeneficiaryName: "Mum", Category: "family", RuleName: "Mum", RecipientCode: "RCP_Mum", Amount: 3_000, Reason: "Salary split"},
		{UserID: u.id, RunID: r.ID, ItemID: r.Items[1].ID, BeneficiaryID: dad, BeneficiaryName: "Dad", Category: "family", RuleName: "Dad", RecipientCode: "RCP_Dad", Amount: 5_000, Reason: "Upkeep"},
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

// settled is a run with Mum's 3,000 pending and Rent's 2,000 paid, from a
// 10,000 income.
func settled(t *testing.T) (*env, user, uuid.UUID, Run) {
	t.Helper()
	e := newEnv(t)
	u := e.user(10_000)
	in := e.income(u, 10_000)
	e.rule(u, "Mum", contracts.RuleToBeneficiary, e.beneficiary(u, "Mum"), contracts.RuleFixed, 3_000, 1)
	w, _ := e.wallet(u, "Rent")
	e.rule(u, "Rent", contracts.RuleToWallet, w, contracts.RuleFixed, 2_000, 2)
	r, err := e.svc.Run(t.Context(), u.id, in, TriggerAutomatic)
	if err != nil {
		t.Fatal(err)
	}
	return e, u, in, r
}

func (e *env) payout() uuid.UUID {
	a, _ := e.ledger.SystemAccount(e.t.Context(), contracts.AccountExternalPayout)
	return a.ID
}

func TestPayoutOutcomes(t *testing.T) {
	t.Parallel()
	type balances struct{ salary, hold, payout int64 }
	tests := []struct {
		name string
		// steps run in order on Mum's item; each is run twice to show a
		// repeat changes nothing.
		steps    []string
		want     balances
		item     ItemStatus
		reason   contracts.PayoutFailure
		run      RunStatus
		toBenefs int64
		journals int
		// notices after the run's own, each sent once despite the repeats.
		notices []contracts.NotificationType
	}{
		{"paid", []string{"paid"}, balances{5_000, 0, 3_000}, ItemSuccessful, "", RunSuccessful, 3_000, 2,
			[]contracts.NotificationType{contracts.NotifyDisbursementReceipt}},
		{"reversed while pending", []string{"reversed"}, balances{8_000, 0, 0}, ItemFailed, contracts.PayoutReversed, RunPartiallyCompleted, 0, 2,
			[]contracts.NotificationType{contracts.NotifyTransferFailed}},
		{"reversed after it was paid", []string{"paid", "reversed"}, balances{8_000, 0, 0}, ItemFailed, contracts.PayoutReversed, RunPartiallyCompleted, 0, 3,
			[]contracts.NotificationType{contracts.NotifyDisbursementReceipt, contracts.NotifyTransferFailed}},
		{"failed late", []string{"failed"}, balances{8_000, 0, 0}, ItemFailed, contracts.PayoutProviderFailed, RunPartiallyCompleted, 0, 2,
			[]contracts.NotificationType{contracts.NotifyTransferFailed}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e, u, in, r := settled(t)
			mum := r.Items[0].ID
			// Transfers records the row when it queues the payout.
			if err := e.history.Record(t.Context(), contracts.HistoryEntry{Source: contracts.SourceSplitItem, SourceID: mum,
				Status: contracts.TransactionPending}); err != nil {
				t.Fatal(err)
			}
			for _, step := range tt.steps {
				for range 2 {
					var err error
					switch step {
					case "paid":
						err = e.svc.PayoutSucceeded(t.Context(), mum)
					case "reversed":
						err = e.svc.PayoutReversed(t.Context(), mum)
					case "failed":
						err = e.svc.PayoutFailed(t.Context(), mum, contracts.PayoutProviderFailed)
					}
					if err != nil {
						t.Fatalf("%s: %v", step, err)
					}
				}
			}
			hold, _ := e.svc.store.holdAccount(t.Context(), u.id)
			got := balances{e.ledger.balance(u.salary), e.ledger.balance(hold), e.ledger.balance(e.payout())}
			if got != tt.want {
				t.Errorf("balances %+v, want %+v", got, tt.want)
			}
			if n := e.ledger.count(); n != tt.journals {
				t.Errorf("%d journals, want %d", n, tt.journals)
			}
			stored := e.stored(in)
			it := stored.Items[0]
			var reason contracts.PayoutFailure
			if it.FailureReason != nil {
				reason = *it.FailureReason
			}
			if it.Status != tt.item || reason != tt.reason || stored.Status != tt.run || stored.ToBeneficiaries != tt.toBenefs ||
				stored.ToWallets+stored.ToBeneficiaries+stored.Remainder != stored.Base {
				t.Errorf("item %s %q, run %+v", it.Status, reason, stored)
			}
			var row contracts.HistoryEntry
			for _, h := range e.history.Entries() {
				if h.SourceID == mum {
					row = h
				}
			}
			wantStatus := map[ItemStatus]contracts.TransactionStatus{ItemSuccessful: contracts.TransactionSuccessful,
				ItemFailed: contracts.TransactionFailed}[tt.item]
			if tt.reason == contracts.PayoutReversed {
				wantStatus = contracts.TransactionReversed
			}
			if row.Status != wantStatus || (tt.item == ItemFailed) != (e.history.Failure(row.Source, mum) != "") {
				t.Errorf("history %s %q, want %s", row.Status, e.history.Failure(row.Source, mum), wantStatus)
			}
			if slices.Contains(tt.steps, "paid") {
				j := e.ledger.journals["payout-paid:"+mum.String()]
				if row.JournalID == nil || *row.JournalID != j.ID || *row.LedgerAccountID != e.payout() {
					t.Errorf("settlement %+v, journal %s", row.Settlement, j.ID)
				}
			}
			want := append([]contracts.NotificationType{contracts.NotifySplitExecuted}, tt.notices...)
			if got := types(e.notes.of(u.id)); !slices.Equal(got, want) {
				t.Errorf("notices %v, want %v", got, want)
			}
		})
	}
}

// A settled outcome is never undone by an earlier one arriving late.
func TestPayoutOutcomesNeverGoBack(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		first  string
		then   string
		wantOK bool
	}{
		{"paid after reversal", "reversed", "paid", false},
		{"paid after failure", "failed", "paid", false},
		{"failed after it was paid", "paid", "failed", false},
		{"reversed after failure", "failed", "reversed", true},
		{"failed after reversal", "reversed", "failed", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e, _, in, r := settled(t)
			mum := r.Items[0].ID
			do := func(step string) error {
				switch step {
				case "paid":
					return e.svc.PayoutSucceeded(t.Context(), mum)
				case "reversed":
					return e.svc.PayoutReversed(t.Context(), mum)
				default:
					return e.svc.PayoutFailed(t.Context(), mum, contracts.PayoutProviderFailed)
				}
			}
			if err := do(tt.first); err != nil {
				t.Fatal(err)
			}
			before, journals := e.stored(in), e.ledger.count()
			if err := do(tt.then); (err == nil) != tt.wantOK {
				t.Errorf("then %s: %v", tt.then, err)
			}
			after := e.stored(in)
			if after.Items[0].Status != before.Items[0].Status || after.Status != before.Status || e.ledger.count() != journals {
				t.Errorf("state moved: %s -> %s, %d -> %d journals", before.Items[0].Status, after.Items[0].Status, journals, e.ledger.count())
			}
		})
	}
}

func TestAWalletItemIsNeverReversed(t *testing.T) {
	t.Parallel()
	e, _, in, r := settled(t)
	if err := e.svc.PayoutReversed(t.Context(), r.Items[1].ID); err == nil {
		t.Error("a paid wallet item was reversed")
	}
	if got := e.stored(in); got.Items[1].Status != ItemSuccessful || e.ledger.count() != 1 {
		t.Errorf("run %+v", got)
	}
}

// Every failure reason a payout can settle with is one the store accepts.
func TestEveryPayoutFailureIsStored(t *testing.T) {
	t.Parallel()
	for _, reason := range []contracts.PayoutFailure{contracts.PayoutKYCRequired, contracts.PayoutTransactionLimit,
		contracts.PayoutDailyLimit, contracts.PayoutRejected, contracts.PayoutProviderFailed, contracts.PayoutReversed,
		contracts.PayoutNotSent} {
		t.Run(string(reason), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			u := e.user(10_000)
			in := e.income(u, 10_000)
			e.rule(u, "Mum", contracts.RuleToBeneficiary, e.beneficiary(u, "Mum"), contracts.RuleFixed, 3_000, 1)
			r, err := e.svc.Run(t.Context(), u.id, in, TriggerAutomatic)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.svc.PayoutFailed(t.Context(), r.Items[0].ID, reason); err != nil {
				t.Fatal(err)
			}
			if it := e.stored(in).Items[0]; it.Status != ItemFailed || *it.FailureReason != reason {
				t.Errorf("item %+v", it)
			}
		})
	}
}
