package reporting

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestDetail(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, mum, run := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	x := payout(u, mum, "Mum", 2_000_000, start)
	x.SplitRunID, x.RuleName = &run, "Mum monthly"
	e.record(x)
	id := e.list(u, contracts.TransactionFilter{}).Transactions[0].ID
	d, err := e.svc.Detail(t.Context(), u, id)
	if err != nil || d.ID != id || *d.SplitRunID != run || *d.Rule != "Mum monthly" || d.ProviderReference != nil ||
		d.FailureReason != nil || d.Fee != 0 || d.ReceiptAvailable || d.Status != contracts.TransactionPending {
		t.Fatalf("pending %+v, %v", d, err)
	}
	why := "Paystack refused it. The money is back in your salary account."
	if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: x.Source, SourceID: x.SourceID,
		ProviderReference: "TRF_1"}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: x.Source, SourceID: x.SourceID,
		Status: contracts.TransactionFailed, FailureReason: why}); err != nil {
		t.Fatal(err)
	}
	d, _ = e.svc.Detail(t.Context(), u, id)
	if d.Status != contracts.TransactionFailed || *d.FailureReason != why || *d.ProviderReference != "TRF_1" || d.ReceiptAvailable {
		t.Errorf("failed %+v", d)
	}
	// A late success can't attach a settlement to a failed row.
	late := e.journal(uuid.Must(uuid.NewV7()), 2_000_000)
	if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: x.Source, SourceID: x.SourceID,
		Status: contracts.TransactionSuccessful, Settlement: late}); err != nil {
		t.Fatal(err)
	}
	if d, _ = e.svc.Detail(t.Context(), u, id); d.Status != contracts.TransactionFailed || d.ReceiptAvailable {
		t.Errorf("after a late success %+v", d)
	}
	for name, who := range map[string]uuid.UUID{"someone else's": uuid.Must(uuid.NewV7())} {
		if _, err := e.svc.Detail(t.Context(), who, id); !errors.Is(err, contracts.ErrTransactionNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.svc.Detail(t.Context(), u, uuid.Must(uuid.NewV7())); !errors.Is(err, contracts.ErrTransactionNotFound) {
		t.Errorf("unknown: %v", err)
	}
}

func TestReceipt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, mum, out := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	x := payout(u, mum, "Mum", 2_000_000, start)
	e.record(x)
	id := e.list(u, contracts.TransactionFilter{}).Transactions[0].ID
	if _, err := e.svc.Receipt(t.Context(), u, id); !errors.Is(err, contracts.ErrReceiptUnavailable) {
		t.Fatalf("pending: %v", err)
	}
	paid := e.journal(out, 2_000_000)
	e.clock.Advance(2 * time.Minute)
	if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: x.Source, SourceID: x.SourceID,
		Status: contracts.TransactionSuccessful, ProviderReference: "TRF_1", Settlement: paid}); err != nil {
		t.Fatal(err)
	}
	if d, _ := e.svc.Detail(t.Context(), u, id); !d.ReceiptAvailable {
		t.Error("detail offers no receipt")
	}
	e.clock.Advance(time.Hour)
	r, err := e.svc.Receipt(t.Context(), u, id)
	if err != nil {
		t.Fatal(err)
	}
	if r.TransactionID != id || r.Reference != x.Reference || *r.ProviderReference != "TRF_1" || r.Amount != 2_000_000 ||
		r.Fee != 0 || r.Status != contracts.TransactionSuccessful || r.Source != "Salary account" || r.Destination != "Mum" ||
		!r.OccurredAt.Equal(start) || !r.CompletedAt.Equal(start.Add(2*time.Minute)) || r.JournalID != *paid.JournalID ||
		!r.IssuedAt.Equal(start.Add(time.Hour+2*time.Minute)) || r.Type != contracts.TransactionBeneficiaryTransfer {
		t.Errorf("receipt %+v", r)
	}
	if _, err := e.svc.Receipt(t.Context(), uuid.Must(uuid.NewV7()), id); !errors.Is(err, contracts.ErrTransactionNotFound) {
		t.Errorf("someone else's: %v", err)
	}

	if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: x.Source, SourceID: x.SourceID,
		Status: contracts.TransactionReversed, FailureReason: "the bank reversed it"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Receipt(t.Context(), u, id); !errors.Is(err, contracts.ErrReceiptUnavailable) {
		t.Errorf("reversed: %v", err)
	}
}

// A receipt is issued only when the ledger journal it names credits the
// row's amount to the row's account.
func TestReceiptReconcilesWithTheLedger(t *testing.T) {
	t.Parallel()
	account := uuid.Must(uuid.NewV7())
	tests := []struct {
		name   string
		ledger func(e *env) contracts.Settlement
		ok     bool
	}{
		{"matches", func(e *env) contracts.Settlement { return e.journal(account, 50_000_000) }, true},
		{"another amount", func(e *env) contracts.Settlement { return e.journal(account, 49_999_999) }, false},
		{"another account", func(e *env) contracts.Settlement {
			s := e.journal(uuid.Must(uuid.NewV7()), 50_000_000)
			s.LedgerAccountID = &account
			return s
		}, false},
		{"a debit, not a credit", func(e *env) contracts.Settlement { return e.journal(account, -50_000_000) }, false},
		{"no such journal", func(*env) contracts.Settlement {
			j := uuid.Must(uuid.NewV7())
			return contracts.Settlement{JournalID: &j, LedgerAccountID: &account}
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			u := uuid.Must(uuid.NewV7())
			x := salary(u, 50_000_000, "T-1", start)
			x.Settlement = tt.ledger(e)
			e.record(x)
			id := e.list(u, contracts.TransactionFilter{}).Transactions[0].ID
			r, err := e.svc.Receipt(t.Context(), u, id)
			if tt.ok != (err == nil) || (err != nil && contracts.KindOf(err) != nil) {
				t.Errorf("receipt %+v, err %v", r, err)
			}
		})
	}
}

func TestSettlementComesInPairs(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	j := uuid.Must(uuid.NewV7())
	x := salary(uuid.Must(uuid.NewV7()), 1, "T", start)
	x.JournalID = &j
	if err := e.svc.Record(t.Context(), x); !errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("record: %v", err)
	}
	if err := e.svc.Progress(t.Context(), contracts.HistoryUpdate{Source: x.Source, SourceID: x.SourceID,
		Settlement: contracts.Settlement{JournalID: &j}}); !errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("progress: %v", err)
	}
}
