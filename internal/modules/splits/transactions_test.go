package splits

import (
	"errors"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// A split that can't be recorded in the history isn't kept.
func TestHistoryFailureUndoesTheRun(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(10_000)
	in := e.income(u, 10_000)
	w, _ := e.wallet(u, "Rent")
	e.rule(u, "Rent", contracts.RuleToWallet, w, contracts.RuleFixed, 2_000, 1)
	down := errors.New("history down")
	e.history.Err = down
	if _, err := e.svc.Run(t.Context(), u.id, in, TriggerAutomatic); !errors.Is(err, down) {
		t.Fatalf("run err = %v, want %v", err, down)
	}
	if e.stored(in) != nil {
		t.Error("the run was kept without its history")
	}
}

func TestFailureMessage(t *testing.T) {
	t.Parallel()
	tests := map[contracts.PayoutFailure]string{
		contracts.PayoutRejected: "Paystack refused it. The money is back in your salary account.",
		contracts.PayoutKYCRequired: "Your identity needs to be verified first. The money is back in your salary account." +
			" Verify your identity before your next split.",
		"something new": "It couldn't be completed. The money is back in your salary account.",
	}
	for reason, want := range tests {
		if got := failureMessage(reason); got != want {
			t.Errorf("%s: %q", reason, got)
		}
	}
}
