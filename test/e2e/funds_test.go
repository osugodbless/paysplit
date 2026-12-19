package e2e

import (
	"net/http"
	"testing"
)

type splitItem struct {
	RuleName   string  `json:"rule_name"`
	Requested  int64   `json:"requested"`
	Available  int64   `json:"available"`
	Actual     int64   `json:"actual"`
	Status     string  `json:"status"`
	SkipReason *string `json:"skip_reason"`
}

type splitRun struct {
	ID              string      `json:"id"`
	Base            int64       `json:"base"`
	ToWallets       int64       `json:"to_wallets"`
	ToBeneficiaries int64       `json:"to_beneficiaries"`
	Remainder       int64       `json:"remainder"`
	Items           []splitItem `json:"items"`
}

func (s *suite) onlyRun(c customer) splitRun {
	s.t.Helper()
	var id string
	s.scan(`SELECT id::text FROM splits.runs WHERE user_id = $1`, []any{c.id}, &id)
	var r splitRun
	s.must(http.StatusOK, http.MethodGet, "/v1/splits/"+id, c.token, nil, &r)
	return r
}

// Rules are paid in priority order while money lasts; one that doesn't fit
// is skipped whole, and later smaller ones are still paid.
func TestInsufficientFunds(t *testing.T) {
	t.Parallel()
	s := newSuite(t)
	ada := s.verified("Ada", "22200000031")
	rent, car, savings := s.wallet(ada, "Rent"), s.wallet(ada, "Car"), s.wallet(ada, "Savings")
	s.rule(ada, "wallet", rent, "fixed", 6_000_000, 1)
	s.rule(ada, "wallet", car, "fixed", 5_000_000, 2)
	s.rule(ada, "wallet", savings, "percentage", 1_000, 3)
	s.payIn(ada, "T-funds-1", 10_000_000)

	r := s.onlyRun(ada)
	if len(r.Items) != 3 {
		t.Fatalf("items %+v", r.Items)
	}
	rentItem, carItem, savingsItem := r.Items[0], r.Items[1], r.Items[2]
	if rentItem.Status != "successful" || rentItem.Actual != 6_000_000 {
		t.Errorf("rent %+v", rentItem)
	}
	if carItem.Status != "skipped" || carItem.SkipReason == nil || *carItem.SkipReason != "insufficient_funds" ||
		carItem.Requested != 5_000_000 || carItem.Available != 4_000_000 || carItem.Actual != 0 {
		t.Errorf("car %+v", carItem)
	}
	if savingsItem.Status != "successful" || savingsItem.Requested != 1_000_000 || savingsItem.Available != 4_000_000 {
		t.Errorf("savings %+v", savingsItem)
	}
	if r.ToWallets != 7_000_000 || r.Remainder != 3_000_000 {
		t.Errorf("run %+v", r)
	}
	for path, want := range map[string]int64{"/v1/wallets/" + rent: 6_000_000, "/v1/wallets/" + car: 0,
		"/v1/wallets/" + savings: 1_000_000, "/v1/salary-account": 3_000_000} {
		if got := s.balance(ada, path); got != want {
			t.Errorf("%s: %d, want %d", path, got, want)
		}
	}
}
