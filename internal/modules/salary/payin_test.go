package salary

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

var paidAt = time.Date(2026, 12, 12, 8, 30, 0, 0, time.UTC)

// active opens an approved user's salary account and returns the user and
// their customer code.
func (e *env) active() (uuid.UUID, string) {
	e.t.Helper()
	u := e.user(true, false)
	if _, _, got := e.call(http.MethodPost, u); got.Status != contracts.SalaryAccountActive {
		e.t.Fatalf("open: %+v", got)
	}
	a, err := e.svc.store.get(e.t.Context(), u)
	if err != nil {
		e.t.Fatal(err)
	}
	return u, *a.CustomerCode
}

func payment(ref, customer string, amount int64) contracts.Transaction {
	at := paidAt
	return contracts.Transaction{Reference: ref, ProviderID: 4099260516, Status: "success", Amount: amount, Currency: "NGN",
		Channel: "dedicated_nuban", CustomerCode: customer, PaidAt: &at}
}

func event(ref string) contracts.WebhookEvent {
	body, _ := json.Marshal(map[string]any{"event": PayinEvent, "data": map[string]any{"reference": ref, "amount": 1}})
	return contracts.WebhookEvent{ID: uuid.Must(uuid.NewV7()), Provider: "paystack", Type: PayinEvent, Payload: body, Attempt: 1}
}

type incomeRow struct {
	id      uuid.UUID
	userID  uuid.UUID
	amount  int64
	channel string
	status  string
	paidAt  time.Time
	journal uuid.UUID
}

func (e *env) incomes() []incomeRow {
	e.t.Helper()
	rows, err := e.pool.Query(e.t.Context(), `SELECT id, user_id, amount, channel, split_status, paid_at, journal_id FROM salary.incomes ORDER BY created_at`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []incomeRow
	for rows.Next() {
		var r incomeRow
		if err := rows.Scan(&r.id, &r.userID, &r.amount, &r.channel, &r.status, &r.paidAt, &r.journal); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func verifies(e *env) int {
	n := 0
	for _, c := range e.provider.Calls() {
		if c == "VerifyTransaction" {
			n++
		}
	}
	return n
}

func TestPayinIsRecorded(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, code := e.active()
	// 500,000.01 naira: kobo are kept exactly.
	e.provider.AddPayment(payment("T685312322670591", code, 50000001))
	if err := e.svc.HandleWebhook(t.Context(), event("T685312322670591")); err != nil {
		t.Fatal(err)
	}
	got := e.incomes()
	if len(got) != 1 || got[0].userID != u || got[0].amount != 50000001 || got[0].status != "unsplit" ||
		got[0].channel != "dedicated_nuban" || !got[0].paidAt.Equal(paidAt) {
		t.Fatalf("incomes %+v", got)
	}
	j := e.ledger.journals["salary:T685312322670591"]
	if j.ID != got[0].journal || j.Kind != "salary_received" || len(j.Entries) != 2 ||
		j.Entries[0].Amount != -50000001 || j.Entries[1].Amount != 50000001 {
		t.Errorf("journal %+v", j)
	}
	funding, _ := e.ledger.SystemAccount(t.Context(), contracts.AccountExternalFunding)
	if j.Entries[0].AccountID != funding.ID {
		t.Error("not debited from external funding")
	}
	if _, _, acct := e.call(http.MethodGet, u); acct.Balance != 50000001 {
		t.Errorf("salary account balance %d", acct.Balance)
	}
	sent := e.notifier.Sent()
	if len(sent) != 1 || sent[0].UserID != u || sent[0].Type != contracts.NotifySalaryReceived ||
		sent[0].EventKey != "T685312322670591" || sent[0].Data["amount_kobo"] != "50000001" {
		t.Errorf("notifications %+v", sent)
	}
	h := e.history.Entries()
	if len(h) != 1 || h[0].UserID != u || h[0].Source != contracts.SourceSalaryIncome || h[0].SourceID != got[0].id ||
		h[0].Type != contracts.TransactionSalaryReceived || h[0].Status != contracts.TransactionSuccessful ||
		h[0].Amount != 50000001 || h[0].Reference != "T685312322670591" || !h[0].OccurredAt.Equal(paidAt) ||
		h[0].DestinationType != contracts.DestinationSalaryAccount || h[0].DestinationID != nil ||
		*h[0].JournalID != j.ID || *h[0].LedgerAccountID != j.Entries[1].AccountID || h[0].ProviderReference != "4099260516" {
		t.Errorf("history %+v", h)
	}
	var audited bool
	for _, ev := range e.auditor.Events() {
		if ev.Action == "salary.received" {
			audited = ev.ActorType == contracts.ActorSystem && ev.Metadata["amount"] == "50000001"
		}
	}
	if !audited {
		t.Errorf("audit %+v", e.auditor.Events())
	}
}

func TestDuplicatePayinsRecordOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	_, code := e.active()
	e.provider.AddPayment(payment("ref-dup", code, 2500000))
	if err := e.svc.HandleWebhook(t.Context(), event("ref-dup")); err != nil {
		t.Fatal(err)
	}
	// A redelivery, or the same payment under another event id, is
	// answered from the database without asking the provider again.
	if err := e.svc.HandleWebhook(t.Context(), event("ref-dup")); err != nil {
		t.Fatal(err)
	}
	if verifies(e) != 1 {
		t.Errorf("%d verify calls", verifies(e))
	}

	e.provider.AddPayment(payment("ref-race", code, 700))
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() { errs[i] = e.svc.HandleWebhook(t.Context(), event("ref-race")) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	got := e.incomes()
	if len(got) != 2 || got[0].amount != 2500000 || got[1].amount != 700 {
		t.Fatalf("incomes %+v", got)
	}
	if n := len(e.notifier.Sent()); n != 2 {
		t.Errorf("%d notifications", n)
	}
	if n := len(e.history.Entries()); n != 2 {
		t.Errorf("%d history entries", n)
	}
}

func TestPayinsNotRecorded(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		event     func(code string) contracts.WebhookEvent
		payment   func(code string) *contracts.Transaction
		fail      error
		permanent error // nil: retried
	}{
		{name: "unknown reference", event: func(string) contracts.WebhookEvent { return event("ref-x") },
			payment: func(string) *contracts.Transaction { return nil }, permanent: contracts.ErrPaymentNotFound},
		{name: "unknown account", event: func(string) contracts.WebhookEvent { return event("ref-x") },
			payment: func(string) *contracts.Transaction { p := payment("ref-x", "CUS_nobody", 100); return &p }, permanent: contracts.ErrNotFound},
		{name: "not paid", event: func(string) contracts.WebhookEvent { return event("ref-x") },
			payment: func(c string) *contracts.Transaction {
				p := payment("ref-x", c, 100)
				p.Status = "abandoned"
				return &p
			}, permanent: contracts.ErrBusinessRule},
		{name: "not naira", event: func(string) contracts.WebhookEvent { return event("ref-x") },
			payment: func(c string) *contracts.Transaction {
				p := payment("ref-x", c, 100)
				p.Currency = "USD"
				return &p
			}, permanent: contracts.ErrBusinessRule},
		{name: "zero amount", event: func(string) contracts.WebhookEvent { return event("ref-x") },
			payment: func(c string) *contracts.Transaction { p := payment("ref-x", c, 0); return &p }, permanent: contracts.ErrBusinessRule},
		{name: "no customer", event: func(string) contracts.WebhookEvent { return event("ref-x") },
			payment: func(string) *contracts.Transaction { p := payment("ref-x", "", 100); return &p }, permanent: contracts.ErrBusinessRule},
		{name: "no reference", event: func(string) contracts.WebhookEvent { return event("") },
			payment: func(string) *contracts.Transaction { return nil }, permanent: contracts.ErrInvalidInput},
		{name: "not json", event: func(string) contracts.WebhookEvent {
			ev := event("ref-x")
			ev.Payload = []byte("{")
			return ev
		}, payment: func(string) *contracts.Transaction { return nil }, permanent: contracts.ErrInvalidInput},
		{name: "provider down", event: func(string) contracts.WebhookEvent { return event("ref-x") },
			payment: func(c string) *contracts.Transaction { p := payment("ref-x", c, 100); return &p },
			fail:    errors.New("paystack: HTTP 502")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			_, code := e.active()
			if p := tt.payment(code); p != nil {
				e.provider.AddPayment(*p)
			}
			if tt.fail != nil {
				e.provider.Fail = func(op string) error {
					if op == "VerifyTransaction" {
						return tt.fail
					}
					return nil
				}
			}
			err := e.svc.HandleWebhook(t.Context(), tt.event(code))
			if err == nil {
				t.Fatal("recorded")
			}
			if tt.permanent == nil && contracts.KindOf(err) != nil || tt.permanent != nil && !errors.Is(err, tt.permanent) {
				t.Errorf("error %v", err)
			}
			if len(e.incomes()) != 0 || len(e.notifier.Sent()) != 0 || len(e.ledger.journals) != 0 {
				t.Error("something was recorded")
			}
		})
	}
}

func TestAFailedPayinLeavesNoIncome(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	_, code := e.active()
	e.provider.AddPayment(payment("ref-n", code, 900))
	e.notifier.Err = fmt.Errorf("outbox down")
	if err := e.svc.HandleWebhook(t.Context(), event("ref-n")); err == nil || contracts.KindOf(err) != nil {
		t.Fatalf("want a retryable error, got %v", err)
	}
	if len(e.incomes()) != 0 {
		t.Fatal("income kept after the notice failed")
	}
	e.notifier.Err = nil
	e.history.Err = fmt.Errorf("history down")
	if err := e.svc.HandleWebhook(t.Context(), event("ref-n")); err == nil || len(e.incomes()) != 0 {
		t.Fatalf("income kept after the history failed: %v", err)
	}
	e.history.Err = nil
	if err := e.svc.HandleWebhook(t.Context(), event("ref-n")); err != nil {
		t.Fatal(err)
	}
	if got := e.incomes(); len(got) != 1 || got[0].journal != e.ledger.journals["salary:ref-n"].ID {
		t.Errorf("retry %+v", got)
	}
}

func TestAccountsReader(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, code := e.active()
	r := accounts{e.svc}
	if got, err := r.IncomeByReference(t.Context(), "T1"); got != nil || err != nil {
		t.Fatalf("before the pay-in: %+v %v", got, err)
	}
	e.provider.AddPayment(payment("T1", code, 25000000))
	if err := e.svc.HandleWebhook(t.Context(), event("T1")); err != nil {
		t.Fatal(err)
	}
	got, err := r.IncomeByReference(t.Context(), "T1")
	rows := e.incomes()
	if err != nil || got == nil || got.UserID != u || got.Amount != 25000000 || got.Reference != "T1" ||
		!got.PaidAt.Equal(paidAt) || got.PaidAt.Location() != time.UTC || got.JournalID != rows[0].journal ||
		got.RecordedAt.Location() != time.UTC || got.ID == uuid.Nil {
		t.Errorf("income: %+v %v", got, err)
	}
	if acc, err := r.Account(t.Context(), u); err != nil || acc.Status != contracts.SalaryAccountActive || acc.Balance != 25000000 {
		t.Errorf("account: %+v %v", acc, err)
	}
	if acc, err := r.Account(t.Context(), e.user(false, false)); err != nil || acc.Status != contracts.SalaryAccountNotStarted {
		t.Errorf("no account: %+v %v", acc, err)
	}
}
