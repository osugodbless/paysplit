package transfers

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/migrations"
	"github.com/osugodbless/paysplit/test/fakes"
)

// 09:00 in Lagos.
var start = time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)

const (
	perTransaction = 100_000_000 // ₦1,000,000
	daily          = 500_000_000 // ₦5,000,000
)

type kyc struct {
	mu       sync.Mutex
	approved map[uuid.UUID]bool
}

func (k *kyc) RequireFinancial(ctx context.Context, u uuid.UUID) error {
	if el, _ := k.Eligibility(ctx, u); !el.CanUseFinancialActions {
		return contracts.ErrKYCRequired
	}
	return nil
}

func (k *kyc) Eligibility(_ context.Context, u uuid.UUID) (contracts.EligibilityStatus, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.approved[u] {
		return contracts.EligibilityStatus{Status: contracts.KYCNotStarted}, nil
	}
	return contracts.EligibilityStatus{Status: contracts.KYCApproved, Tier: 1, CanUseFinancialActions: true,
		PerTransactionLimit: perTransaction, DailyLimit: daily}, nil
}

type failed struct {
	item   uuid.UUID
	reason contracts.PayoutFailure
}

// outcomes records settled payouts; err, if set, is returned instead.
type outcomes struct {
	mu       sync.Mutex
	calls    []failed
	paid     []uuid.UUID
	reversed []uuid.UUID
	err      error
}

func (o *outcomes) PayoutSucceeded(_ context.Context, itemID uuid.UUID) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.err != nil {
		return o.err
	}
	o.paid = append(o.paid, itemID)
	return nil
}

func (o *outcomes) PayoutReversed(_ context.Context, itemID uuid.UUID) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.err != nil {
		return o.err
	}
	o.reversed = append(o.reversed, itemID)
	return nil
}

func (o *outcomes) PayoutFailed(_ context.Context, itemID uuid.UUID, reason contracts.PayoutFailure) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.err != nil {
		return o.err
	}
	o.calls = append(o.calls, failed{itemID, reason})
	return nil
}

func (o *outcomes) failed() []failed {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.calls)
}

type env struct {
	t        *testing.T
	pool     *pgxpool.Pool
	m        *Module
	provider *fakes.PaymentProvider
	kyc      *kyc
	outcomes *outcomes
	auditor  *fakes.Auditor
	notes    *notices
	history  *fakes.History
	clock    *fakes.Clock
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	e := &env{t: t, pool: pool, provider: fakes.NewPaymentProvider(), kyc: &kyc{approved: map[uuid.UUID]bool{}},
		outcomes: &outcomes{}, auditor: &fakes.Auditor{}, notes: &notices{}, history: &fakes.History{}, clock: fakes.NewClock(start)}
	e.m = New(Deps{DB: pool, UoW: database.NewUnitOfWork(pool), Sender: e.provider, Verifier: e.provider, Eligibility: e.kyc,
		Auditor: e.auditor, Notifier: e.notes, History: e.history, Clock: e.clock, IDs: uuid.NewV7, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	e.m.SetPayoutOutcomes(e.outcomes)
	return e
}

func (e *env) user() uuid.UUID {
	u := uuid.Must(uuid.NewV7())
	e.kyc.mu.Lock()
	e.kyc.approved[u] = true
	e.kyc.mu.Unlock()
	return u
}

// queue queues a payout for a new split item and returns the item.
func (e *env) queue(user uuid.UUID, amount int64) uuid.UUID {
	e.t.Helper()
	item := uuid.Must(uuid.NewV7())
	e.queueItem(user, item, amount)
	return item
}

func (e *env) queueItem(user, item uuid.UUID, amount int64) {
	e.t.Helper()
	if err := e.m.Payouts().Queue(e.t.Context(), contracts.PayoutRequest{UserID: user, RunID: uuid.Must(uuid.NewV7()),
		ItemID: item, BeneficiaryID: uuid.Must(uuid.NewV7()), BeneficiaryName: "Mum", Category: "family", RuleName: "Mum monthly",
		RecipientCode: "RCP_mum", Amount: amount,
		Reason: "Monthly upkeep"}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) send() int {
	e.t.Helper()
	n, err := e.m.Worker().SendDue(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

// only returns the item's single transfer.
func (e *env) only(item uuid.UUID) Transfer {
	e.t.Helper()
	ts, err := e.m.service.store.itemTransfers(e.t.Context(), item)
	if err != nil {
		e.t.Fatal(err)
	}
	if len(ts) != 1 {
		e.t.Fatalf("item has %d transfers, want 1", len(ts))
	}
	return ts[0]
}

func (e *env) actions() []string {
	var out []string
	for _, ev := range e.auditor.Events() {
		out = append(out, ev.Action)
	}
	return out
}

func TestSendSubmitsAQueuedTransfer(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	item := e.queue(e.user(), 5_000_000)
	if n := e.send(); n != 1 {
		t.Fatalf("sent %d", n)
	}
	tr := e.only(item)
	sent := e.provider.Transfers()
	want := []contracts.TransferInput{{Reference: tr.ID.String(), RecipientCode: "RCP_mum", Amount: 5_000_000, Reason: "Monthly upkeep"}}
	if !slices.Equal(sent, want) {
		t.Fatalf("provider got %+v", sent)
	}
	if tr.Status != StatusSubmitted || tr.Attempt != 1 || tr.Reference != tr.ID.String() || tr.TransferCode == nil ||
		*tr.TransferCode != "TRF_fake1" || tr.SentAt == nil || !tr.SentAt.Equal(start) || tr.FailureReason != nil {
		t.Errorf("transfer %+v", tr)
	}
	if got := e.outcomes.failed(); len(got) != 0 {
		t.Errorf("failed payouts %v", got)
	}
	if got := e.actions(); !slices.Equal(got, []string{"transfer.submitted"}) {
		t.Errorf("audit %v", got)
	}
	if n := e.send(); n != 0 || len(e.provider.Transfers()) != 1 {
		t.Errorf("a second pass sent %d", n)
	}
	h := e.history.Entries()
	if len(h) != 1 || h[0].Source != contracts.SourceSplitItem || h[0].SourceID != item ||
		h[0].Type != contracts.TransactionBeneficiaryTransfer || h[0].Status != contracts.TransactionPending ||
		h[0].Amount != 5_000_000 || h[0].Reference != tr.Reference || h[0].Description != "Transfer to Mum" ||
		h[0].Category != "family" || h[0].DestinationName != "Mum" || h[0].DestinationType != contracts.DestinationBeneficiary ||
		*h[0].DestinationID != tr.BeneficiaryID || !h[0].OccurredAt.Equal(start) || h[0].RuleName != "Mum monthly" ||
		h[0].SplitRunID == nil || h[0].ProviderReference != "TRF_fake1" {
		t.Errorf("history %+v", h)
	}
}

func TestRejectedTransferReleasesItsMoney(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.provider.Fail = func(op string) error {
		if op == "InitiateTransfer" {
			return errors.Join(contracts.ErrTransferRejected, errors.New("invalid_transfer_recipient"))
		}
		return nil
	}
	item := e.queue(e.user(), 5_000_000)
	e.send()
	tr := e.only(item)
	if tr.Status != StatusFailed || tr.FailureReason == nil || *tr.FailureReason != contracts.PayoutRejected ||
		tr.LastError == nil || tr.TransferCode != nil {
		t.Errorf("transfer %+v", tr)
	}
	if got := e.outcomes.failed(); !slices.Equal(got, []failed{{item, contracts.PayoutRejected}}) {
		t.Errorf("failed payouts %v", got)
	}
	if got := e.actions(); !slices.Equal(got, []string{"transfer.failed"}) {
		t.Errorf("audit %v", got)
	}
	if h := e.history.Entries(); len(h) != 1 || h[0].Status != contracts.TransactionPending || h[0].ProviderReference != "" {
		t.Errorf("history %+v", h)
	}
}

func TestUnknownOutcomeKeepsTheMoneyHeld(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.provider.Fail = func(op string) error { return errors.New("context deadline exceeded") }
	item := e.queue(e.user(), 5_000_000)
	e.send()
	tr := e.only(item)
	if tr.Status != StatusUnknown || tr.LastError == nil || tr.SentAt == nil || tr.FailureReason != nil {
		t.Errorf("transfer %+v", tr)
	}
	if got := e.outcomes.failed(); len(got) != 0 {
		t.Errorf("an unknown outcome released the money: %v", got)
	}
	// An uncertain outcome is never shown as a failure.
	if h := e.history.Entries(); len(h) != 1 || h[0].Status != contracts.TransactionPending {
		t.Errorf("history %+v", h)
	}
	e.provider.Fail = nil
	if n := e.send(); n != 0 {
		t.Errorf("an unknown transfer was sent again")
	}
	if calls := e.provider.Calls(); len(calls) != 1 {
		t.Errorf("provider calls %v", calls)
	}
}

func TestLimitsAndEligibility(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// sentBefore is kobo already sent, at sentAt.
		sentBefore int64
		sentAt     time.Time
		approved   bool
		amount     int64
		want       contracts.PayoutFailure // "" means sent
	}{
		{"within limits", 0, start, true, perTransaction, ""},
		{"not verified", 0, start, false, 1_000, contracts.PayoutKYCRequired},
		{"over the transaction limit", 0, start, true, perTransaction + 1, contracts.PayoutTransactionLimit},
		{"exactly the daily limit", daily - perTransaction, start, true, perTransaction, ""},
		{"over the daily limit", daily - perTransaction + 1, start, true, perTransaction, contracts.PayoutDailyLimit},
		// 23:59 in Lagos the day before is yesterday, though it is the same UTC day.
		{"yesterday in Lagos", daily, time.Date(2026, 12, 12, 22, 59, 0, 0, time.UTC), true, perTransaction, ""},
		{"midnight in Lagos", daily, time.Date(2026, 12, 12, 23, 0, 0, 0, time.UTC), true, perTransaction, contracts.PayoutDailyLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			u := e.user()
			for left := tt.sentBefore; left > 0; left -= min(left, perTransaction) {
				e.clock.Set(tt.sentAt)
				e.queue(u, min(left, perTransaction))
				e.send()
			}
			e.clock.Set(start)
			if !tt.approved {
				e.kyc.mu.Lock()
				delete(e.kyc.approved, u)
				e.kyc.mu.Unlock()
			}
			before := len(e.provider.Transfers())
			item := e.queue(u, tt.amount)
			e.send()
			tr := e.only(item)
			sent := len(e.provider.Transfers()) > before
			if tt.want == "" {
				if tr.Status != StatusSubmitted || !sent {
					t.Errorf("not sent: %+v", tr)
				}
				return
			}
			if sent || tr.Status != StatusFailed || tr.FailureReason == nil || *tr.FailureReason != tt.want || tr.SentAt != nil {
				t.Errorf("sent %v, transfer %+v", sent, tr)
			}
			if got := e.outcomes.failed(); !slices.Contains(got, failed{item, tt.want}) {
				t.Errorf("failed payouts %v", got)
			}
		})
	}
}

func TestOneLiveTransferPerItem(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user()
	item := e.queue(u, 5_000_000)
	e.queueItem(u, item, 5_000_000)
	first := e.only(item)

	// The database refuses a second live attempt however it is written.
	_, err := e.pool.Exec(t.Context(), `
		INSERT INTO transfers.transfers (id, user_id, run_id, item_id, beneficiary_id, recipient_code, amount, reason,
		                                 attempt, reference, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, 'RCP_mum', 1, '', 2, $1::text, 'queued', now(), now())`,
		uuid.Must(uuid.NewV7()), u, first.RunID, item, first.BeneficiaryID)
	if err == nil {
		t.Fatal("a second live transfer was stored")
	}

	// Once the first attempt failed, a new one gets the next attempt number
	// and its own reference.
	e.provider.Fail = func(string) error { return contracts.ErrTransferRejected }
	e.send()
	e.queueItem(u, item, 5_000_000)
	ts, err := e.m.service.store.itemTransfers(t.Context(), item)
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 2 || ts[0].Status != StatusFailed || ts[1].Status != StatusQueued || ts[1].Attempt != 2 ||
		ts[1].Reference == ts[0].Reference {
		t.Errorf("attempts %+v", ts)
	}
}

func TestQueueRefusesAnIncompleteRequest(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user()
	ok := contracts.PayoutRequest{UserID: u, RunID: uuid.New(), ItemID: uuid.New(), BeneficiaryID: uuid.New(),
		RecipientCode: "RCP_mum", Amount: 1}
	for name, change := range map[string]func(*contracts.PayoutRequest){
		"zero amount":  func(r *contracts.PayoutRequest) { r.Amount = 0 },
		"no recipient": func(r *contracts.PayoutRequest) { r.RecipientCode = "" },
		"no item":      func(r *contracts.PayoutRequest) { r.ItemID = uuid.Nil },
		"no user":      func(r *contracts.PayoutRequest) { r.UserID = uuid.Nil },
	} {
		r := ok
		change(&r)
		if err := e.m.Payouts().Queue(t.Context(), r); !errors.Is(err, contracts.ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A failure that can't be settled leaves the transfer sending, so the
// money stays held until the transfer is verified.
func TestUnsettledFailureStaysSending(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.provider.Fail = func(string) error { return contracts.ErrTransferRejected }
	e.outcomes.err = errors.New("database is down")
	item := e.queue(e.user(), 5_000_000)
	if _, err := e.m.Worker().SendDue(t.Context()); err == nil {
		t.Fatal("no error")
	}
	if tr := e.only(item); tr.Status != StatusSending || tr.SentAt == nil {
		t.Errorf("transfer %+v", tr)
	}
}

// A transfer whose failure can't be settled waits a minute, and the
// transfers behind it are still sent.
func TestStuckTransferDoesNotBlockTheQueue(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	stuck := e.user()
	e.kyc.mu.Lock()
	delete(e.kyc.approved, stuck)
	e.kyc.mu.Unlock()
	first := e.queue(stuck, 1_000)
	e.clock.Advance(time.Second)
	second := e.queue(e.user(), 1_000)
	e.outcomes.err = errors.New("database is down")

	n, err := e.m.Worker().SendDue(t.Context())
	if err == nil || n != 2 {
		t.Fatalf("took %d: %v", n, err)
	}
	if tr := e.only(second); tr.Status != StatusSubmitted {
		t.Errorf("the transfer behind was %s", tr.Status)
	}
	tr := e.only(first)
	var next time.Time
	if err := e.pool.QueryRow(t.Context(), `SELECT next_attempt_at FROM transfers.transfers WHERE id = $1`, tr.ID).Scan(&next); err != nil {
		t.Fatal(err)
	}
	if tr.Status != StatusQueued || tr.LastError == nil || !next.Equal(start.Add(time.Second+retryDelay)) {
		t.Errorf("stuck transfer %+v, next attempt %v", tr, next)
	}
	if n := e.send(); n != 0 {
		t.Errorf("retried %d before its time", n)
	}

	e.outcomes.mu.Lock()
	e.outcomes.err = nil
	e.outcomes.mu.Unlock()
	e.clock.Advance(retryDelay)
	e.send()
	if tr := e.only(first); tr.Status != StatusFailed || *tr.FailureReason != contracts.PayoutKYCRequired {
		t.Errorf("after the wait %+v", tr)
	}
}

// Workers racing over one queue send each transfer once, and never take a
// user past their daily limit.
func TestConcurrentWorkers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	busy := e.user()
	var items []uuid.UUID
	for range 8 {
		items = append(items, e.queue(busy, perTransaction))
	}
	for range 8 {
		items = append(items, e.queue(e.user(), 1_000))
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := e.m.Worker().SendDue(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	sent := e.provider.Transfers()
	refs := map[string]bool{}
	var busyKobo int64
	for _, s := range sent {
		if refs[s.Reference] {
			t.Errorf("reference %s sent twice", s.Reference)
		}
		refs[s.Reference] = true
		if s.Amount == perTransaction {
			busyKobo += s.Amount
		}
	}
	if busyKobo != daily {
		t.Errorf("the busy user sent %d, want the daily limit %d", busyKobo, daily)
	}
	if len(sent) != 5+8 {
		t.Errorf("sent %d transfers, want 13", len(sent))
	}
	for _, item := range items {
		tr := e.only(item)
		if tr.Status != StatusSubmitted && tr.Status != StatusFailed {
			t.Errorf("transfer left %s", tr.Status)
		}
		if tr.Status == StatusFailed && *tr.FailureReason != contracts.PayoutDailyLimit {
			t.Errorf("failed for %s", *tr.FailureReason)
		}
	}
	if got := e.outcomes.failed(); len(got) != 3 {
		t.Errorf("%d payouts released, want 3", len(got))
	}
}

// notices records every Notify call, repeats included.
type notices struct {
	mu   sync.Mutex
	sent []contracts.Notification
}

func (n *notices) Notify(_ context.Context, note contracts.Notification) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent = append(n.sent, note)
	return nil
}

func (n *notices) all() []contracts.Notification {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.sent)
}
