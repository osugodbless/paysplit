package e2e

import (
	"net/http"
	"sync"
	"testing"

	"github.com/google/uuid"
)

// Many Run Now requests for the same waiting salary at once, each with its
// own key, split it exactly once; the same key at once gives one run.
func TestConcurrentRunNow(t *testing.T) {
	t.Parallel()
	s := newSuite(t)
	ada := s.verified("Ada", "22200000021")
	// Salary that arrives before any rule is active waits, unsplit.
	s.payIn(ada, "T-runnow-1", 10_000_000)
	s.payIn(ada, "T-runnow-2", 4_000_000)
	rent := s.wallet(ada, "Rent")
	s.rule(ada, "wallet", rent, "percentage", 2_500, 1)
	var first string
	s.scan(`SELECT id::text FROM salary.incomes WHERE provider_reference = 'T-runnow-1'`, nil, &first)

	statuses := make([]int, 12)
	var wg sync.WaitGroup
	for i := range statuses {
		wg.Go(func() {
			statuses[i] = s.request(http.MethodPost, "/v1/splits/run-now", ada.token, uuid.NewString(),
				map[string]any{"income_id": first}).status
		})
	}
	wg.Wait()
	created := 0
	for _, st := range statuses {
		switch st {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
		default:
			t.Errorf("run now: %d", st)
		}
	}
	if created != 1 {
		t.Errorf("%d of %d concurrent runs created, want 1: %v", created, len(statuses), statuses)
	}

	// The same key sent at once: one split, every answer the same run.
	key := uuid.NewString()
	runs := make([]string, 6)
	codes := make([]int, 6)
	for i := range runs {
		wg.Go(func() {
			r := s.request(http.MethodPost, "/v1/splits/run-now", ada.token, key, map[string]any{"all": true})
			codes[i] = r.status
			runs[i] = string(r.data)
		})
	}
	wg.Wait()
	var replayed string
	for i, c := range codes {
		switch {
		case c == http.StatusCreated && replayed == "":
			replayed = runs[i]
		case c == http.StatusCreated && runs[i] != replayed:
			t.Errorf("the same key gave two different runs")
		case c == http.StatusConflict:
		case c != http.StatusCreated:
			t.Errorf("same key: %d", c)
		}
	}

	var splits int
	s.scan(`SELECT count(*) FROM splits.runs`, nil, &splits)
	if splits != 2 {
		t.Errorf("%d split runs, want 2", splits)
	}
	if got := s.balance(ada, "/v1/wallets/"+rent); got != 3_500_000 {
		t.Errorf("rent %d, want 3500000", got)
	}
}
