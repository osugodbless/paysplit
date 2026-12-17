package splits

import (
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// Runs looked up by income match the user's own history and detail.
func TestRunsForIncomes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user(1_000_000)
	w, _ := e.wallet(u, "Rent")
	e.rule(u, "Rent", contracts.RuleToWallet, w, contracts.RuleFixed, 1_000, 1)
	e.rule(u, "Mum", contracts.RuleToBeneficiary, e.beneficiary(u, "Mum"), contracts.RuleFixed, 2_000, 2)
	e.rule(u, "Big", contracts.RuleToWallet, w, contracts.RuleFixed, 900_000, 3)
	split := e.income(u, 10_000)
	r, err := e.svc.Run(t.Context(), u.id, split, TriggerAutomatic)
	if err != nil {
		t.Fatal(err)
	}
	unsplit := e.income(u, 20_000)

	got, err := e.svc.RunsForIncomes(t.Context(), []uuid.UUID{split, unsplit, uuid.Must(uuid.NewV7())})
	if err != nil {
		t.Fatal(err)
	}
	history, err := e.svc.History(t.Context(), u.id, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(history.Runs) != 1 || got[split] != history.Runs[0] {
		t.Errorf("by income %+v, history %+v", got, history.Runs)
	}
	if none, err := e.svc.RunsForIncomes(t.Context(), nil); err != nil || len(none) != 0 {
		t.Errorf("no incomes: %v, %v", none, err)
	}

	run, err := e.svc.RunForIncome(t.Context(), split)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := e.svc.Detail(t.Context(), u.id, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if run == nil || run.ID != detail.ID || len(run.Items) != 3 || run.Items[2].SkipReason == nil ||
		*run.Items[2].SkipReason != "insufficient_funds" || run.Items[1].Transfer != nil && run.Items[1].Transfer.Status == "" {
		t.Errorf("run for income %+v", run)
	}
	for i := range run.Items {
		if run.Items[i].Status != detail.Items[i].Status || run.Items[i].RuleName != detail.Items[i].RuleName {
			t.Errorf("item %d: %+v, detail %+v", i, run.Items[i], detail.Items[i])
		}
	}
	if none, err := e.svc.RunForIncome(t.Context(), unsplit); err != nil || none != nil {
		t.Errorf("unsplit income: %+v, %v", none, err)
	}
}
