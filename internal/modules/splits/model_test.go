package splits

import "testing"

func TestRollUp(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		items []ItemStatus
		want  RunStatus
	}{
		{"nothing", nil, RunFailed},
		{"all paid", []ItemStatus{ItemSuccessful, ItemSuccessful}, RunSuccessful},
		{"paid and skipped", []ItemStatus{ItemSuccessful, ItemSkipped}, RunPartiallyCompleted},
		{"paid and failed", []ItemStatus{ItemFailed, ItemSuccessful}, RunPartiallyCompleted},
		{"all skipped", []ItemStatus{ItemSkipped, ItemSkipped}, RunFailed},
		{"all failed", []ItemStatus{ItemFailed}, RunFailed},
		{"a transfer waiting", []ItemStatus{ItemSuccessful, ItemPending}, RunPending},
		{"waiting beside a skip", []ItemStatus{ItemPending, ItemSkipped, ItemFailed}, RunPending},
	}
	for _, tc := range tests {
		items := make([]Item, len(tc.items))
		for i, s := range tc.items {
			items[i].Status = s
		}
		if got := rollUp(items); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}
