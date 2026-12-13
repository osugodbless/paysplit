package notify

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

func salary(key string) contracts.Notification {
	return contracts.Notification{
		UserID: ada, Type: contracts.NotifySalaryReceived, EventKey: key,
		Data: map[string]string{"amount_kobo": "50000000"},
	}
}

func TestNotifyRecordsAndQueues(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if err := e.m.Notifier().Notify(t.Context(), salary("income-1")); err != nil {
		t.Fatal(err)
	}
	var title, body string
	var readAt *string
	err := e.pool.QueryRow(t.Context(), `SELECT title, body, read_at::text FROM notify.notifications`).Scan(&title, &body, &readAt)
	if err != nil || title != "Salary received" || body != "We received ₦500,000.00 in your salary account." || readAt != nil {
		t.Errorf("notification = %q / %q read=%v, %v", title, body, readAt, err)
	}
	out := e.outbox(t)
	if len(out) != 1 || out[0].Status != "pending" || out[0].Attempts != 0 || !out[0].NextAttemptAt.Equal(start) {
		t.Errorf("outbox = %+v", out)
	}
}

func TestDuplicateEventNotifiesOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	n := salary("income-1")
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for range 10 {
		wg.Go(func() { errs <- e.m.Notifier().Notify(context.Background(), n) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("duplicate Notify() = %v, want nil", err)
		}
	}
	changed := n
	changed.Data = map[string]string{"amount_kobo": "1"}
	if err := e.m.Notifier().Notify(t.Context(), changed); err != nil {
		t.Fatal(err)
	}
	if got, want := [2]int{e.count(t, "notify.notifications"), e.count(t, "notify.email_outbox")}, [2]int{1, 1}; got != want {
		t.Errorf("notifications, outbox = %v, want %v", got, want)
	}

	// Same key, different user or type: separate events.
	other := n
	other.UserID = uuid.MustParse("0193f0a2-7c1e-7b55-9d2a-0000000000bb")
	receipt := contracts.Notification{UserID: ada, Type: contracts.NotifyDisbursementReceipt, EventKey: "income-1",
		Data: map[string]string{"amount_kobo": "1", "recipient": "Mum"}}
	for _, x := range []contracts.Notification{other, receipt} {
		if err := e.m.Notifier().Notify(t.Context(), x); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.count(t, "notify.notifications"); got != 3 {
		t.Errorf("notifications = %d, want 3", got)
	}
}

func TestOptionalNoticeSwitchedOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	svc := e.m.Service()
	if err := svc.SetEmailPreference(t.Context(), ada, contracts.NotifySalaryReceived, false); err != nil {
		t.Fatal(err)
	}
	if err := svc.Notify(t.Context(), salary("income-1")); err != nil {
		t.Fatal(err)
	}
	if n, q := e.count(t, "notify.notifications"), e.count(t, "notify.email_outbox"); n != 1 || q != 0 {
		t.Errorf("switched off: notifications %d, outbox %d, want 1, 0", n, q)
	}
	if err := svc.SetEmailPreference(t.Context(), ada, contracts.NotifySalaryReceived, true); err != nil {
		t.Fatal(err)
	}
	if err := svc.Notify(t.Context(), salary("income-2")); err != nil {
		t.Fatal(err)
	}
	if q := e.count(t, "notify.email_outbox"); q != 1 {
		t.Errorf("switched back on: outbox %d, want 1", q)
	}
}

func TestMandatoryNoticesCannotBeSwitchedOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, typ := range []contracts.NotificationType{
		contracts.NotifyWelcome, contracts.NotifyVerificationResult,
		contracts.NotifyTransferFailed, contracts.NotifySecurityAlert, contracts.NotifyEmailVerification,
		contracts.NotifyPasswordReset,
	} {
		if err := e.m.Service().SetEmailPreference(t.Context(), ada, typ, false); !errors.Is(err, contracts.ErrBusinessRule) {
			t.Errorf("%s: err = %v, want ErrBusinessRule", typ, err)
		}
	}
	if err := e.m.Service().SetEmailPreference(t.Context(), ada, "birthday", false); !errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("unknown type: err = %v, want ErrInvalidInput", err)
	}
	// The table refuses a mandatory type even if the service is bypassed.
	_, err := e.pool.Exec(t.Context(), `INSERT INTO notify.notification_preferences VALUES ($1, 'transfer_failed', false, now())`, ada)
	if err == nil {
		t.Error("table accepted a preference for a mandatory type")
	}
	n := contracts.Notification{UserID: ada, Type: contracts.NotifyTransferFailed, EventKey: "t-1",
		Data: map[string]string{"amount_kobo": "100", "recipient": "Mum", "reason": "the bank refused it"}}
	if err := e.m.Notifier().Notify(t.Context(), n); err != nil {
		t.Fatal(err)
	}
	if q := e.count(t, "notify.email_outbox"); q != 1 {
		t.Errorf("mandatory notice: outbox %d, want 1", q)
	}
}

func TestNotifyRejectsInvalid(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	many := map[string]string{"amount_kobo": "1"}
	for i := range maxDataKeys {
		many[strings.Repeat("k", i+1)] = "v"
	}
	with := func(f func(*contracts.Notification)) contracts.Notification { n := salary("k"); f(&n); return n }
	for name, n := range map[string]contracts.Notification{
		"no user":        with(func(n *contracts.Notification) { n.UserID = uuid.Nil }),
		"no event key":   with(func(n *contracts.Notification) { n.EventKey = "" }),
		"long event key": with(func(n *contracts.Notification) { n.EventKey = strings.Repeat("k", maxEventKeyLen+1) }),
		"NUL event key":  with(func(n *contracts.Notification) { n.EventKey = "k\x00" }),
		"unknown type":   with(func(n *contracts.Notification) { n.Type = "birthday" }),
		"missing data":   with(func(n *contracts.Notification) { n.Data = nil }),
		"bad amount":     with(func(n *contracts.Notification) { n.Data = map[string]string{"amount_kobo": "lots"} }),
		"too much data":  with(func(n *contracts.Notification) { n.Data = many }),
	} {
		if err := e.m.Notifier().Notify(t.Context(), n); !errors.Is(err, contracts.ErrInvalidInput) {
			t.Errorf("%s: err = %v, want ErrInvalidInput", name, err)
		}
	}
	if n := e.count(t, "notify.notifications"); n != 0 {
		t.Errorf("invalid notices wrote %d rows", n)
	}
}

// User-entered data with bad bytes must not fail the event being reported.
func TestNotifyCleansData(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	n := contracts.Notification{UserID: ada, Type: contracts.NotifyDisbursementReceipt, EventKey: "t-1",
		Data: map[string]string{"amount_kobo": "100", "recipient": "Mu\x00m\xff" + strings.Repeat("é", 300)}}
	if err := e.m.Notifier().Notify(t.Context(), n); err != nil {
		t.Fatalf("Notify() = %v", err)
	}
	var body string
	if err := e.pool.QueryRow(t.Context(), `SELECT body FROM notify.notifications`).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(body, "₦1.00 was sent to Mu�m�é") || len(body) > 300 {
		t.Errorf("body = %q (%d bytes)", body, len(body))
	}
}

func TestNotifyJoinsUnitOfWork(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	failed := errors.New("the reported event failed")
	err := database.NewUnitOfWork(e.pool).Do(t.Context(), func(ctx context.Context) error {
		if err := e.m.Notifier().Notify(ctx, salary("income-1")); err != nil {
			return err
		}
		return failed
	})
	if !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if n, q := e.count(t, "notify.notifications"), e.count(t, "notify.email_outbox"); n != 0 || q != 0 {
		t.Errorf("rolled back event left notifications %d, outbox %d", n, q)
	}
}

// The database accepts the email verification type, and its email is queued.
func TestEmailVerificationNoticeIsQueued(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	n := contracts.Notification{UserID: ada, Type: contracts.NotifyEmailVerification, EventKey: "token-1",
		Data: map[string]string{"code": "042917", "minutes": "15"}}
	if err := e.m.Notifier().Notify(t.Context(), n); err != nil {
		t.Fatal(err)
	}
	if q := e.count(t, "notify.email_outbox"); q != 1 {
		t.Errorf("outbox %d, want 1", q)
	}
}
