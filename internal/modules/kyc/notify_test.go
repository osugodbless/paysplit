package kyc

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestResultNotice(t *testing.T) {
	t.Parallel()
	u := uuid.Must(uuid.NewV7())
	tests := []struct {
		name    string
		from    contracts.KYCStatus
		to      contracts.KYCStatus
		reason  string
		sent    bool
		result  string
		message string
	}{
		{"approved", contracts.KYCInProgress, contracts.KYCApproved, "", true, "approved", "Your identity is verified"},
		{"action required uses the reason", contracts.KYCInProgress, contracts.KYCActionRequired, "Check your name.", true, "needs your attention", "Check your name."},
		{"action required without a reason", contracts.KYCInProgress, contracts.KYCActionRequired, "", true, "needs your attention", "Open PaySplit"},
		{"another failed attempt is told too", contracts.KYCActionRequired, contracts.KYCActionRequired, "Check the number.", true, "needs your attention", "Check the number."},
		{"pending review", contracts.KYCInProgress, contracts.KYCPendingReview, "", true, "in review", "reviewing"},
		{"rejected uses the reason", contracts.KYCPendingReview, contracts.KYCRejected, "Documents didn't match.", true, "unsuccessful", "Documents didn't match."},
		{"reverification", contracts.KYCApproved, contracts.KYCReverificationRequired, "", true, "needed again", "Verify your identity again"},
		{"in progress is not told", contracts.KYCNotStarted, contracts.KYCInProgress, "", false, "", ""},
		{"no change is not told", contracts.KYCApproved, contracts.KYCApproved, "", false, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			next := profile{UserID: u, Status: tt.to, Reason: tt.reason, UpdatedAt: t0}
			n, ok := resultNotice(tt.from, next)
			if ok != tt.sent {
				t.Fatalf("sent = %v", ok)
			}
			if !ok {
				return
			}
			if n.UserID != u || n.Type != contracts.NotifyVerificationResult || n.Data["result"] != tt.result ||
				!strings.Contains(n.Data["message"], tt.message) || !strings.HasPrefix(n.EventKey, string(tt.to)+":") {
				t.Errorf("%+v", n)
			}
		})
	}
	a, _ := resultNotice(contracts.KYCInProgress, profile{UserID: u, Status: contracts.KYCActionRequired, UpdatedAt: t0})
	b, _ := resultNotice(contracts.KYCInProgress, profile{UserID: u, Status: contracts.KYCActionRequired, UpdatedAt: t0.Add(time.Microsecond)})
	if a.EventKey == b.EventKey {
		t.Error("two changes share an event key")
	}
}

func results(e *env) []string {
	var out []string
	for _, n := range e.notifier.Sent() {
		out = append(out, n.Data["result"])
	}
	return out
}

func TestResultsAreToldOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t) // liveness required
	ctx := t.Context()
	u := uuid.Must(uuid.NewV7())
	if err := e.svc.Begin(ctx, u, "bvn", "22222222229"); err != nil {
		t.Fatal(err)
	}
	steps := []struct{ check, outcome string }{
		{"lookup", "found"},    // in_progress, waiting for liveness: nothing to tell
		{"liveness", "review"}, // pending_review
		{"liveness", "review"}, // repeated callback
		{"decision", "approved"},
		{"decision", "approved"}, // repeated callback
	}
	for _, s := range steps {
		if err := e.result(u, s.check, s.outcome); err != nil {
			t.Fatalf("%s/%s: %v", s.check, s.outcome, err)
		}
	}
	if got := strings.Join(results(e), ","); got != "in review,approved" {
		t.Errorf("told %q", got)
	}
}

func TestAFailedNoticeUndoesTheChange(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, false)
	ctx := t.Context()
	u := uuid.Must(uuid.NewV7())
	if err := e.svc.Begin(ctx, u, "nin", "70123456789"); err != nil {
		t.Fatal(err)
	}
	e.notifier.Err = errors.New("outbox unavailable")
	if err := e.result(u, "lookup", "found"); err == nil {
		t.Fatal("the change went through without its notice")
	}
	if _, st := e.status(u); string(st["status"]) != `"in_progress"` {
		t.Errorf("status %s", st["status"])
	}
	e.notifier.Err = nil
	if err := e.result(u, "lookup", "found"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(results(e), ","); got != "approved" {
		t.Errorf("told %q", got)
	}
}

func TestIdentitySubmissionsAreTold(t *testing.T) {
	t.Parallel()
	e := newIdentityEnv(t, false, testKey)
	u := e.user("Grace", "Lovelace", "NG")
	e.bvn(u, bvnAda)
	e.clock.Advance(time.Minute)
	e.bvn(u, bvnAda)
	e.profiles.set(u, "Ada", "Lovelace", "NG")
	e.clock.Advance(time.Minute)
	e.bvn(u, bvnAda)
	sent := e.notifier.Sent()
	if got := strings.Join(results(e.env), ","); got != "needs your attention,needs your attention,approved" {
		t.Fatalf("told %q", got)
	}
	if !strings.Contains(sent[0].Data["message"], "doesn't match this BVN") {
		t.Errorf("mismatch notice %q", sent[0].Data["message"])
	}
	for _, n := range sent {
		for _, v := range n.Data {
			if strings.Contains(v, bvnAda) {
				t.Errorf("notice holds the number: %q", v)
			}
		}
	}
}
