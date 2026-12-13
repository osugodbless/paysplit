package reporting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/test/fakes"
)

// calendar is a fake salary calendar: the users paid on each date.
type calendar map[string][]uuid.UUID

func (c calendar) PaidOn(_ context.Context, day time.Time, after uuid.UUID, limit int) ([]uuid.UUID, error) {
	ids := slices.Clone(c[day.In(lagos).Format(time.DateOnly)])
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	var out []uuid.UUID
	for _, id := range ids {
		if bytes.Compare(id[:], after[:]) > 0 && len(out) < limit {
			out = append(out, id)
		}
	}
	return out, nil
}

// activeRules is a fake rule reader: how many active rules each user has.
type activeRules map[uuid.UUID]int

func (r activeRules) ActiveRules(_ context.Context, userID uuid.UUID) ([]contracts.RuleResponse, error) {
	return make([]contracts.RuleResponse, r[userID]), nil
}

type noticeEnv struct {
	*env
	notifier *fakes.Notifier
	auditor  *fakes.Auditor
	calendar calendar
	rules    activeRules
}

// newNoticeEnv starts on Thursday 24 December 2026, 11:00 in Lagos.
func newNoticeEnv(t *testing.T) *noticeEnv {
	t.Helper()
	e := &noticeEnv{env: newEnv(t), notifier: &fakes.Notifier{}, auditor: &fakes.Auditor{}, calendar: calendar{},
		rules: activeRules{}}
	e.clock.Set(time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC))
	e.m = e.module(nil)
	e.svc = e.m.service
	return e
}

func (e *noticeEnv) module(res *httpx.Responder) *Module {
	m := New(Deps{DB: e.pool, Ledger: e.ledger, UoW: database.NewUnitOfWork(e.pool), Clock: e.clock, IDs: uuid.NewV7,
		Notifier: e.notifier, Calendar: e.calendar, Auditor: e.auditor, Responder: res, Sessions: roles{},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	m.SetSources(Sources{Rules: e.rules})
	return m
}

func (e *noticeEnv) send(batch int) contracts.NoticeRunResponse {
	e.t.Helper()
	out, err := e.svc.SendNotices(e.t.Context(), batch)
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *noticeEnv) sent(typ contracts.NotificationType) []contracts.Notification {
	var out []contracts.Notification
	for _, n := range e.notifier.Sent() {
		if n.Type == typ {
			out = append(out, n)
		}
	}
	return out
}

func (e *noticeEnv) run(job, period string) (sent int, done bool) {
	e.t.Helper()
	err := e.pool.QueryRow(e.t.Context(), `SELECT sent, completed_at IS NOT NULL FROM reporting.scheduled_runs
		WHERE job = $1 AND period = $2`, job, period).Scan(&sent, &done)
	if err != nil {
		e.t.Fatal(err)
	}
	return sent, done
}

func (e *noticeEnv) count(query string) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(e.t.Context(), query).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func newUser() uuid.UUID { return uuid.Must(uuid.NewV7()) }

func TestSendNotices(t *testing.T) {
	t.Parallel()
	e := newNoticeEnv(t)
	lagosTime := func(month time.Month, day, hour, minute int) time.Time {
		return time.Date(2026, month, day, hour, minute, 0, 0, lagos)
	}
	ada, bola, chidi, dayo, emeka := newUser(), newUser(), newUser(), newUser(), newUser()
	wallet := newUser()
	alloc := payout(ada, wallet, "Rent", 10_000_000, lagosTime(11, 5, 9, 1))
	alloc.Type, alloc.Status, alloc.DestinationType = contracts.TransactionWalletAllocation, contracts.TransactionSuccessful,
		contracts.DestinationWallet
	sent := payout(ada, newUser(), "Mum", 2_000_000, lagosTime(11, 5, 9, 1))
	sent.Status = contracts.TransactionSuccessful
	waiting := payout(ada, newUser(), "Landlord", 500_000, lagosTime(11, 5, 9, 1))
	e.record(
		salary(ada, 50_000_000, "T-ada", lagosTime(11, 5, 9, 0)), alloc, sent, waiting,
		// Only a transfer still waiting: nothing happened yet, so no summary.
		payout(bola, newUser(), "Mum", 1_000, lagosTime(11, 20, 9, 0)),
		// 00:30 on 1 December in Lagos is still 30 November in UTC.
		salary(chidi, 1_000, "T-chidi", lagosTime(12, 1, 0, 30)),
		// 00:30 on 1 November in Lagos is 31 October in UTC.
		salary(dayo, 7_000, "T-dayo", lagosTime(11, 1, 0, 30)),
	)
	e.calendar["2026-12-25"] = []uuid.UUID{ada, emeka}
	e.rules[ada] = 2

	out := e.send(noticeBatch)
	want := contracts.NoticeRunResponse{
		MonthlySummaries: contracts.NoticePass{Period: "2026-11", Sent: 2, Done: true},
		SplitReminders:   contracts.NoticePass{Period: "2026-12-25", Sent: 1, Done: true},
	}
	if out != want {
		t.Fatalf("got %+v, want %+v", out, want)
	}
	summaries := e.sent(contracts.NotifyMonthlySummary)
	byUser := map[uuid.UUID]map[string]string{}
	for _, n := range summaries {
		if n.EventKey != "2026-11" {
			t.Errorf("summary event key %q", n.EventKey)
		}
		byUser[n.UserID] = n.Data
	}
	wantData := map[uuid.UUID]map[string]string{
		ada:  {"month": "November 2026", "received_kobo": "50000000", "allocated_kobo": "12000000"},
		dayo: {"month": "November 2026", "received_kobo": "7000", "allocated_kobo": "0"},
	}
	if len(byUser) != len(wantData) {
		t.Errorf("summaries for %d users, want ada and dayo: %v", len(byUser), summaries)
	}
	for user, data := range wantData {
		if got := byUser[user]; got == nil || got["month"] != data["month"] || got["received_kobo"] != data["received_kobo"] ||
			got["allocated_kobo"] != data["allocated_kobo"] {
			t.Errorf("summary %v, want %v", got, data)
		}
	}
	reminders := e.sent(contracts.NotifySplitReminder)
	if len(reminders) != 1 || reminders[0].UserID != ada || reminders[0].EventKey != "2026-12-25" ||
		reminders[0].Data["date"] != "Friday 25 December" {
		t.Errorf("reminders %+v: want one to ada, who has rules", reminders)
	}

	// Done passes send nothing more, however often they are called.
	for range 3 {
		if again := e.send(noticeBatch); again.MonthlySummaries.Sent != 0 || again.SplitReminders.Sent != 0 ||
			!again.MonthlySummaries.Done || !again.SplitReminders.Done {
			t.Fatalf("again: %+v", again)
		}
	}
	if n := len(e.notifier.Sent()); n != 3 {
		t.Errorf("%d notices after repeats, want 3", n)
	}
	if sent, done := e.run(jobSummary, "2026-11"); sent != 2 || !done {
		t.Errorf("summary run: sent %d, done %v", sent, done)
	}
}

func TestSendNoticesPeriods(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, now, month, day string
	}{
		{"a December morning", "2026-12-24T10:00:00Z", "2026-11", "2026-12-25"},
		{"New Year's Day in Lagos, still 2026 in UTC", "2026-12-31T23:30:00Z", "2026-12", "2027-01-02"},
		{"New Year's Eve in Lagos", "2026-12-31T22:59:59Z", "2026-11", "2027-01-01"},
		{"end of February", "2027-02-28T12:00:00Z", "2027-01", "2027-03-01"},
		{"leap day", "2028-02-28T12:00:00Z", "2028-01", "2028-02-29"},
	}
	for _, tt := range tests {
		e := newNoticeEnv(t)
		now, err := time.Parse(time.RFC3339, tt.now)
		if err != nil {
			t.Fatal(err)
		}
		e.clock.Set(now)
		out := e.send(noticeBatch)
		if out.MonthlySummaries.Period != tt.month || out.SplitReminders.Period != tt.day {
			t.Errorf("%s: month %s, day %s; want %s, %s", tt.name, out.MonthlySummaries.Period,
				out.SplitReminders.Period, tt.month, tt.day)
		}
	}
}

// Users are handled in batches that each commit with their progress.
func TestSendNoticesInBatches(t *testing.T) {
	t.Parallel()
	e := newNoticeEnv(t)
	const users = 25
	var reminded []uuid.UUID
	for i := range users {
		u := newUser()
		e.record(salary(u, 1_000, "T-"+u.String(), time.Date(2026, 11, 10, 9, 0, 0, 0, lagos)))
		if i%2 == 0 {
			reminded = append(reminded, u)
			e.rules[u] = 1
		}
		e.calendar["2026-12-25"] = append(e.calendar["2026-12-25"], u)
	}
	var passes []contracts.NoticeRunResponse
	for {
		out := e.send(10)
		passes = append(passes, out)
		if out.MonthlySummaries.Done && out.SplitReminders.Done {
			break
		}
		if len(passes) > 10 {
			t.Fatal("never done")
		}
	}
	var summaries, reminders []int
	for _, p := range passes {
		summaries, reminders = append(summaries, p.MonthlySummaries.Sent), append(reminders, p.SplitReminders.Sent)
	}
	// Reminders skip users without rules, so a batch of 10 sends 5.
	if !slices.Equal(summaries, []int{10, 10, 5}) || !slices.Equal(reminders, []int{5, 5, 3}) {
		t.Errorf("per batch: summaries %v, reminders %v", summaries, reminders)
	}
	if got := len(e.sent(contracts.NotifyMonthlySummary)); got != users {
		t.Errorf("%d summaries, want %d", got, users)
	}
	var got []uuid.UUID
	for _, n := range e.sent(contracts.NotifySplitReminder) {
		got = append(got, n.UserID)
	}
	slices.SortFunc(got, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	slices.SortFunc(reminded, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	if !slices.Equal(got, reminded) {
		t.Errorf("reminded %d users, want the %d with rules", len(got), len(reminded))
	}
	if sent, done := e.run(jobReminder, "2026-12-25"); sent != len(reminded) || !done {
		t.Errorf("reminder run: sent %d, done %v", sent, done)
	}
}

// A batch that fails keeps its place: nothing is skipped and nothing counted.
func TestSendNoticesFailureResumes(t *testing.T) {
	t.Parallel()
	e := newNoticeEnv(t)
	for range 3 {
		u := newUser()
		e.record(salary(u, 1_000, "T-"+u.String(), time.Date(2026, 11, 10, 9, 0, 0, 0, lagos)))
	}
	e.notifier.Err = errors.New("notify down")
	if _, err := e.svc.SendNotices(t.Context(), 2); err == nil || !strings.Contains(err.Error(), "monthly_summary 2026-11") {
		t.Fatalf("err = %v", err)
	}
	// The run row was rolled back with the batch, so the next call starts over.
	if n := e.count(`SELECT count(*) FROM reporting.scheduled_runs`); n != 0 {
		t.Errorf("%d run rows after a failed first batch, want 0", n)
	}
	e.notifier.Err = nil
	e.send(2)
	e.send(2)
	if got := len(e.sent(contracts.NotifyMonthlySummary)); got != 3 {
		t.Errorf("%d summaries after recovering, want 3", got)
	}
}

// Callers at the same time take turns: every user is handled exactly once.
func TestSendNoticesConcurrently(t *testing.T) {
	t.Parallel()
	e := newNoticeEnv(t)
	const users = 30
	for range users {
		u := newUser()
		e.record(salary(u, 1_000, "T-"+u.String(), time.Date(2026, 11, 10, 9, 0, 0, 0, lagos)))
		e.calendar["2026-12-25"] = append(e.calendar["2026-12-25"], u)
		e.rules[u] = 1
	}
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for range 6 {
		wg.Go(func() {
			for {
				out, err := e.svc.SendNotices(t.Context(), 4)
				if err != nil {
					errs <- err
					return
				}
				if out.MonthlySummaries.Done && out.SplitReminders.Done {
					return
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	// sent counts every user handled, duplicates included: the fake ignores
	// a repeat, so a user handled twice would show here as more than 30.
	for _, job := range []struct{ name, period string }{{jobSummary, "2026-11"}, {jobReminder, "2026-12-25"}} {
		if sent, done := e.run(job.name, job.period); sent != users || !done {
			t.Errorf("%s: sent %d, done %v; want %d, true", job.name, sent, done, users)
		}
	}
	if got := len(e.notifier.Sent()); got != 2*users {
		t.Errorf("%d notices, want %d", got, 2*users)
	}
}

func TestSendNoticesNeedsItsSources(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if _, err := e.svc.SendNotices(t.Context(), noticeBatch); !errors.Is(err, errNoSources) {
		t.Errorf("err = %v, want errNoSources", err)
	}
}

func TestNoticeSenderRound(t *testing.T) {
	t.Parallel()
	e := newNoticeEnv(t)
	for range noticeBatch + 5 {
		u := newUser()
		e.record(salary(u, 1_000, "T-"+u.String(), time.Date(2026, 11, 10, 9, 0, 0, 0, lagos)))
	}
	var logs bytes.Buffer
	sender := &NoticeSender{s: e.svc, log: slog.New(slog.NewTextHandler(&logs, nil))}
	sender.round(t.Context())
	if got := len(e.sent(contracts.NotifyMonthlySummary)); got != noticeBatch+5 {
		t.Errorf("one round sent %d summaries, want every one: %d", got, noticeBatch+5)
	}
	if !strings.Contains(logs.String(), "scheduled notices sent") {
		t.Errorf("no progress logged: %s", logs.String())
	}
	e.clock.Set(time.Date(2027, 1, 5, 10, 0, 0, 0, time.UTC))
	e.notifier.Err = errors.New("notify down")
	e.record(salary(newUser(), 1_000, "T-dec", time.Date(2026, 12, 10, 9, 0, 0, 0, lagos)))
	logs.Reset()
	sender.round(t.Context())
	if !strings.Contains(logs.String(), "notify down") {
		t.Errorf("failure not logged: %s", logs.String())
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- sender.Run(ctx) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run didn't stop")
	}
}

// roles maps bearer tokens to principals: "ada" a user, "admin" an admin.
type roles struct{}

var adminID = uuid.MustParse("0193f0a2-7c1e-7b55-9d2a-0000000000ff")

func (roles) VerifyAccessToken(_ context.Context, token string) (contracts.Principal, error) {
	switch token {
	case "admin":
		return contracts.Principal{UserID: adminID, Role: contracts.RoleAdmin}, nil
	case "ada":
		return contracts.Principal{UserID: newUser(), Role: contracts.RoleUser}, nil
	}
	return contracts.Principal{}, contracts.ErrInvalidSession
}

func TestHandleRunNotices(t *testing.T) {
	t.Parallel()
	e := newNoticeEnv(t)
	u := newUser()
	e.record(salary(u, 1_000, "T-1", time.Date(2026, 11, 10, 9, 0, 0, 0, lagos)))
	mux := http.NewServeMux()
	e.module(httpx.NewResponder(slog.New(slog.NewTextHandler(io.Discard, nil)))).RegisterRoutes(mux)
	call := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/admin/notices/run", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	for token, code := range map[string]int{"": http.StatusUnauthorized, "ada": http.StatusForbidden} {
		if rec := call(token); rec.Code != code {
			t.Errorf("token %q: %d %s", token, rec.Code, rec.Body)
		}
	}
	if n := len(e.notifier.Sent()); n != 0 {
		t.Fatalf("a refused call sent %d notices", n)
	}
	rec := call("admin")
	var body struct {
		Data contracts.NoticeRunResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("admin: %d %s", rec.Code, rec.Body)
	}
	if body.Data.MonthlySummaries != (contracts.NoticePass{Period: "2026-11", Sent: 1, Done: true}) {
		t.Errorf("response %+v", body.Data)
	}
	events := e.auditor.Events()
	if len(events) != 1 || events[0].Action != "notices.sent" || events[0].ActorID != adminID ||
		events[0].Metadata["summaries"] != "1" || events[0].Metadata["summary_month"] != "2026-11" {
		t.Errorf("audit %+v", events)
	}
	// If the audit can't be written, the batch rolls back with it.
	e.auditor.Err = errors.New("audit down")
	e.record(salary(newUser(), 1_000, "T-2", time.Date(2026, 11, 11, 9, 0, 0, 0, lagos)))
	e.clock.Set(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
	if rec := call("admin"); rec.Code != http.StatusInternalServerError {
		t.Errorf("audit down: %d %s", rec.Code, rec.Body)
	}
	if n := e.count(`SELECT count(*) FROM reporting.scheduled_runs WHERE period = '2026-12-27'`); n != 0 {
		t.Errorf("the reminder run committed without its audit: %d rows", n)
	}
}
