package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func (f *flow) adminToken(email string) string {
	f.t.Helper()
	f.must(http.StatusAccepted, http.MethodPost, "/v1/auth/signup", "", map[string]string{"first_name": "Ada", "last_name": "Admin",
		"email": email, "password": "correct-horse-battery", "confirm_password": "correct-horse-battery"})
	f.exec(`UPDATE auth.users SET email_verified_at = now(), role = 'admin' WHERE email = $1`, email)
	var login struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodPost, "/v1/admin/auth/login", "",
		map[string]string{"email": email, "password": "correct-horse-battery"}), &login)
	return login.AccessToken
}

// splitUser is a verified user with one active wallet rule.
func (f *flow) splitUser(email string) (string, string) {
	f.t.Helper()
	tok, customer := f.verifiedUser(email)
	w := id(f.t, f.must(http.StatusCreated, http.MethodPost, "/v1/wallets", tok, map[string]string{"name": "Rent", "category": "rent"}))
	r := id(f.t, f.must(http.StatusCreated, http.MethodPost, "/v1/rules", tok, map[string]any{"name": "Rent",
		"destination_type": "wallet", "destination_id": w, "method": "fixed", "amount": 3_000_000, "priority": 1}))
	f.must(http.StatusOK, http.MethodPost, "/v1/rules/"+r+"/activate", tok, nil)
	return tok, customer
}

// Scheduled notices on the real modules: a switched-off notice reaches the
// inbox without an email, mandatory notices are always emailed, and running
// the notices again sends nothing twice.
func TestScheduledNoticesRespectPreferences(t *testing.T) {
	t.Parallel()
	f := newFlow(t)
	// The background sender's first round finds nothing due; wait for it so
	// it can't race the round this test starts.
	f.waitFor(`SELECT count(*) = 2 FROM reporting.scheduled_runs WHERE completed_at IS NOT NULL`)

	adaTok, adaCustomer := f.splitUser("ada.notices@example.com")
	bolaTok, bolaCustomer := f.splitUser("bola.notices@example.com")
	f.must(http.StatusUnprocessableEntity, http.MethodPut, "/v1/notifications/preferences", adaTok,
		map[string]any{"preferences": []map[string]any{{"type": "monthly_summary", "email": false}, {"type": "security_alert", "email": false}}})
	f.must(http.StatusOK, http.MethodPut, "/v1/notifications/preferences", adaTok, map[string]any{"preferences": []map[string]any{
		{"type": "salary_received", "email": false}, {"type": "monthly_summary", "email": false}, {"type": "split_reminder", "email": false}}})

	f.payIn(adaCustomer, "T-notices-ada", 10_000_000, "")
	f.payIn(bolaCustomer, "T-notices-bola", 8_000_000, "")
	f.waitFor(`SELECT count(*) = 2 FROM reporting.transactions WHERE type = 'wallet_allocation'`)

	// Move the month's history into last month, and make tomorrow payday.
	lagos := time.FixedZone("WAT", 3600)
	now := time.Now().In(lagos)
	lastMonth := time.Date(now.Year(), now.Month(), 1, 12, 0, 0, 0, lagos).AddDate(0, 0, -15)
	tomorrow := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, lagos)
	f.exec(`UPDATE reporting.transactions SET occurred_at = $1`, lastMonth)
	f.exec(`UPDATE auth.users SET salary_day = $1 WHERE role = 'user'`, tomorrow.Day())
	f.exec(`DELETE FROM reporting.scheduled_runs`)

	admin := f.adminToken("admin.notices@example.com")
	f.must(http.StatusForbidden, http.MethodPost, "/v1/admin/notices/run", bolaTok, nil)
	var out contracts.NoticeRunResponse
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodPost, "/v1/admin/notices/run", admin, nil), &out)
	want := contracts.NoticeRunResponse{
		MonthlySummaries: contracts.NoticePass{Period: lastMonth.Format("2006-01"), Sent: 2, Done: true},
		SplitReminders:   contracts.NoticePass{Period: tomorrow.Format(time.DateOnly), Sent: 2, Done: true},
	}
	if out != want {
		t.Fatalf("run: %+v, want %+v", out, want)
	}
	_ = json.Unmarshal(f.must(http.StatusOK, http.MethodPost, "/v1/admin/notices/run", admin, nil), &out)
	if out.MonthlySummaries.Sent != 0 || out.SplitReminders.Sent != 0 {
		t.Errorf("second run sent %+v", out)
	}

	type notice struct{ inbox, emails int }
	got := map[string]notice{}
	rows, err := f.pool.Query(t.Context(), `
		SELECT split_part(u.email, '.', 1) || ' ' || n.type, count(*), count(o.id)
		  FROM notify.notifications n
		  JOIN auth.users u ON u.id = n.user_id
		  LEFT JOIN notify.email_outbox o ON o.notification_id = n.id
		 WHERE n.type IN ('salary_received', 'split_executed', 'monthly_summary', 'split_reminder')
		 GROUP BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var key string
		var n notice
		if err := rows.Scan(&key, &n.inbox, &n.emails); err != nil {
			t.Fatal(err)
		}
		got[key] = n
	}
	for key, n := range map[string]notice{
		"ada salary_received": {1, 0}, "ada split_executed": {1, 1}, "ada monthly_summary": {1, 0}, "ada split_reminder": {1, 0},
		"bola salary_received": {1, 1}, "bola split_executed": {1, 1}, "bola monthly_summary": {1, 1}, "bola split_reminder": {1, 1},
	} {
		if got[key] != n {
			t.Errorf("%s: inbox %d, emails %d; want %d, %d", key, got[key].inbox, got[key].emails, n.inbox, n.emails)
		}
	}

	var body string
	f.scan(`SELECT n.body FROM notify.notifications n JOIN auth.users u ON u.id = n.user_id
		WHERE u.email = 'bola.notices@example.com' AND n.type = 'monthly_summary'`, nil, &body)
	if wantBody := "In " + lastMonth.Format("January 2006") + " you received ₦80,000.00 and split ₦30,000.00."; body != wantBody {
		t.Errorf("summary %q, want %q", body, wantBody)
	}
	f.scan(`SELECT n.body FROM notify.notifications n JOIN auth.users u ON u.id = n.user_id
		WHERE u.email = 'bola.notices@example.com' AND n.type = 'split_reminder'`, nil, &body)
	if !strings.Contains(body, tomorrow.Format("Monday 2 January")) {
		t.Errorf("reminder %q doesn't name %s", body, tomorrow.Format("Monday 2 January"))
	}
	var audited int
	f.scan(`SELECT count(*) FROM audit.audit_logs WHERE action = 'notices.sent'`, nil, &audited)
	if audited != 2 {
		t.Errorf("%d audit events, want 2", audited)
	}
}
