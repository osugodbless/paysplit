package transfers

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestCompare(t *testing.T) {
	t.Parallel()
	reported := func(status string, amount int64) *contracts.TransferResult {
		return &contracts.TransferResult{Status: status, Amount: amount}
	}
	tests := []struct {
		name     string
		status   Status
		reported *contracts.TransferResult
		want     []string
	}{
		{"paid and paid", StatusSuccessful, reported("success", 500), nil},
		{"paid, reversed since", StatusSuccessful, reported("reversed", 500), []string{contracts.FindingTransferStatus}},
		{"paid, failed there", StatusSuccessful, reported("failed", 500), []string{contracts.FindingTransferStatus}},
		{"paid, still pending there", StatusSuccessful, reported("pending", 500), []string{contracts.FindingTransferStatus}},
		{"paid, unknown there", StatusSuccessful, nil, []string{contracts.FindingTransferMissing}},
		{"paid, another amount", StatusSuccessful, reported("success", 499), []string{contracts.FindingTransferAmount}},
		{"paid, both wrong", StatusSuccessful, reported("failed", 499), []string{contracts.FindingTransferAmount, contracts.FindingTransferStatus}},
		{"reversed and reversed", StatusReversed, reported("reversed", 500), nil},
		{"reversed, paid there", StatusReversed, reported("success", 500), []string{contracts.FindingTransferStatus}},
		{"reversed, unknown there", StatusReversed, nil, []string{contracts.FindingTransferMissing}},
		{"failed and failed", StatusFailed, reported("failed", 500), nil},
		{"failed, reversed there", StatusFailed, reported("reversed", 500), nil},
		{"failed, unknown there", StatusFailed, nil, nil},
		{"failed, paid there", StatusFailed, reported("success", 500), []string{contracts.FindingTransferStatus}},
		{"failed, still pending there", StatusFailed, reported("otp", 500), []string{contracts.FindingTransferStatus}},
	}
	for _, tt := range tests {
		tr := Transfer{ID: uuid.Must(uuid.NewV7()), Status: tt.status, Amount: 500, Reference: "ref-1"}
		got := compare(tr, tt.reported)
		var kinds []string
		for _, f := range got {
			kinds = append(kinds, f.Kind)
			if f.EntityID != tr.ID || f.EntityType != "transfer" || f.Expected != 500 || f.Detail == "" {
				t.Errorf("%s: finding %+v", tt.name, f)
			}
		}
		if !slices.Equal(kinds, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, kinds, tt.want)
		}
	}
}

// The check asks the provider only about transfers settled in the last
// week that reached it, and reports each disagreement it injects.
func TestSettledCheck(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	check := e.m.SettledCheck()
	if check.Name() != "transfers" {
		t.Errorf("name %q", check.Name())
	}
	settle := func(amount int64, status, event string) Transfer {
		t.Helper()
		tr := e.sent(amount)
		e.provider.SetTransferStatus(tr.Reference, status)
		if err := e.event(event, tr.Reference); err != nil {
			t.Fatal(err)
		}
		return tr
	}
	settle(1_000, "success", "transfer.success")
	reversedLater := settle(2_000, "success", "transfer.success")
	settle(3_000, "failed", "transfer.failed")
	resized := settle(4_000, "success", "transfer.success")
	ghost := settle(5_000, "success", "transfer.success")
	old := settle(6_000, "success", "transfer.success")
	e.sent(7_000)
	// Never reached the provider: its user isn't verified.
	notSent := e.queue(uuid.Must(uuid.NewV7()), 8_000)
	e.send()

	// What a missed webhook or a manual edit would leave behind.
	e.provider.SetTransferStatus(reversedLater.Reference, "reversed")
	for sql, id := range map[string]uuid.UUID{
		`UPDATE transfers.transfers SET amount = amount + 1 WHERE id = $1`:                         resized.ID,
		`UPDATE transfers.transfers SET reference = 'ghost-' || id WHERE id = $1`:                  ghost.ID,
		`UPDATE transfers.transfers SET updated_at = updated_at - interval '8 days' WHERE id = $1`: old.ID,
	} {
		if _, err := e.pool.Exec(t.Context(), sql, id); err != nil {
			t.Fatal(err)
		}
	}

	before := len(e.provider.Calls())
	got, err := check.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	found := map[uuid.UUID][]string{}
	for _, f := range got {
		found[f.EntityID] = append(found[f.EntityID], f.Kind)
	}
	want := map[uuid.UUID][]string{
		reversedLater.ID: {contracts.FindingTransferStatus},
		resized.ID:       {contracts.FindingTransferAmount},
		ghost.ID:         {contracts.FindingTransferMissing},
	}
	if len(found) != len(want) {
		t.Errorf("findings %v", found)
	}
	for id, kinds := range want {
		if !slices.Equal(found[id], kinds) {
			t.Errorf("transfer %s: %v, want %v", id, found[id], kinds)
		}
	}
	// paid, reversedLater, failed, resized and ghost; not old, in flight or
	// never sent.
	if calls := len(e.provider.Calls()) - before; calls != 5 {
		t.Errorf("%d provider calls, want 5", calls)
	}
	if tr := e.only(notSent); tr.Status != StatusFailed || tr.SentAt != nil {
		t.Fatalf("not sent: %+v", tr)
	}

	// The provider failing for any transfer fails the check, so nothing it
	// found before is cleared on a guess.
	e.provider.Fail = func(op string) error {
		if op == "VerifyTransfer" {
			return errors.New("provider timeout")
		}
		return nil
	}
	if _, err := check.Check(t.Context()); err == nil || !strings.Contains(err.Error(), "provider timeout") {
		t.Errorf("provider down: %v", err)
	}
	e.provider.Fail = nil
	e.clock.Advance(8 * 24 * time.Hour)
	if got, err := check.Check(t.Context()); err != nil || len(got) != 0 {
		t.Errorf("a week later: %+v %v", got, err)
	}
}
