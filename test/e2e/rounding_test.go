package e2e

import (
	"fmt"
	"net/http"
	"testing"
)

// Percentages are of the salary, rounded down to the kobo, and the
// remainder stays in the salary account: every kobo is accounted for, for
// salaries that don't divide evenly, a single kobo, and a full 100%.
func TestRoundingAccountsForEveryKobo(t *testing.T) {
	t.Parallel()
	s := newSuite(t)
	ada := s.verified("Ada", "22200000061")
	bps := []int64{3_333, 3_333, 3_334} // exactly 100%
	wallets := make([]string, len(bps))
	for i, bp := range bps {
		wallets[i] = s.wallet(ada, fmt.Sprintf("W%d", i))
		s.rule(ada, "wallet", wallets[i], "percentage", bp, i+1)
	}
	// A fourth percentage would pass 100%: refused when it is made.
	extra := s.wallet(ada, "Extra")
	if r := s.request(http.MethodPost, "/v1/rules", ada.token, "", map[string]any{"name": "Extra", "destination_type": "wallet",
		"destination_id": extra, "method": "percentage", "basis_points": 1, "priority": 4}); r.status != http.StatusUnprocessableEntity ||
		r.code != "rule_percentages_over_100" {
		t.Errorf("over 100%%: %d %q", r.status, r.code)
	}

	want := make([]int64, len(bps))
	var kept int64
	for i, amount := range []int64{1, 7, 9_999, 100_001, 12_345_679, 99_999_999} {
		ref := fmt.Sprintf("T-round-%d", i)
		s.payIn(ada, ref, amount)
		var id string
		s.scan(`SELECT r.id::text FROM splits.runs r JOIN salary.incomes i ON i.id = r.income_id WHERE i.provider_reference = $1`,
			[]any{ref}, &id)
		var r splitRun
		s.must(http.StatusOK, http.MethodGet, "/v1/splits/"+id, ada.token, nil, &r)
		var allocated int64
		for k, item := range r.Items {
			share := amount * bps[k] / 10_000
			if item.Actual != share {
				t.Errorf("%d kobo, rule %d: got %d, want %d", amount, k, item.Actual, share)
			}
			if share == 0 && (item.Status != "skipped" || item.SkipReason == nil || *item.SkipReason != "zero_amount") {
				t.Errorf("%d kobo, rule %d: a zero share is %+v", amount, k, item)
			}
			allocated += item.Actual
			want[k] += share
		}
		if r.Base != amount || r.ToWallets != allocated || r.Remainder != amount-allocated || r.Remainder < 0 || r.Remainder >= 3 {
			t.Errorf("%d kobo: base %d, wallets %d, remainder %d", amount, r.Base, r.ToWallets, r.Remainder)
		}
		kept += r.Remainder
	}
	for k, w := range wallets {
		if got := s.balance(ada, "/v1/wallets/"+w); got != want[k] {
			t.Errorf("wallet %d: %d, want %d", k, got, want[k])
		}
	}
	if got := s.balance(ada, "/v1/salary-account"); got != kept {
		t.Errorf("salary %d, want the remainders %d", got, kept)
	}
}
