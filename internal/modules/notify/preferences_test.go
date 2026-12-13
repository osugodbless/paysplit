package notify

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func (e env) prefs(t *testing.T) map[contracts.NotificationType]contracts.NotificationPreference {
	t.Helper()
	got, err := e.m.Service().Preferences(t.Context(), ada)
	if err != nil {
		t.Fatal(err)
	}
	out := map[contracts.NotificationType]contracts.NotificationPreference{}
	for _, p := range got.Preferences {
		out[p.Type] = p
	}
	return out
}

func set(updates ...contracts.NotificationPreferenceUpdate) contracts.UpdateNotificationPreferencesRequest {
	return contracts.UpdateNotificationPreferencesRequest{Preferences: updates}
}

// Every notice a template exists for is listed in settings, and only
// those, so a new notice can't be added without a preference.
func TestEveryNoticeIsListed(t *testing.T) {
	t.Parallel()
	listed := map[contracts.NotificationType]bool{}
	for _, k := range kinds {
		if listed[k.t] || k.desc == "" {
			t.Errorf("%s listed twice or without a description", k.t)
		}
		listed[k.t] = true
	}
	for typ := range templates {
		if !listed[typ] {
			t.Errorf("%s has a template but no preference", typ)
		}
	}
	if len(listed) != len(templates) {
		t.Errorf("%d listed, %d templates", len(listed), len(templates))
	}
	for typ := range optional {
		if !listed[typ] {
			t.Errorf("optional %s is not listed", typ)
		}
	}
}

func TestPreferences(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	got := e.prefs(t)
	wantOptional := []contracts.NotificationType{contracts.NotifySalaryReceived, contracts.NotifyDisbursementReceipt,
		contracts.NotifySplitReminder, contracts.NotifyMonthlySummary}
	for typ, p := range got {
		if p.Mandatory == slices.Contains(wantOptional, typ) || !p.Email {
			t.Errorf("default %+v", p)
		}
	}
	out, err := e.m.Service().SetPreferences(t.Context(), ada, set(
		contracts.NotificationPreferenceUpdate{Type: contracts.NotifyMonthlySummary, Email: false},
		contracts.NotificationPreferenceUpdate{Type: contracts.NotifySplitReminder, Email: false},
		contracts.NotificationPreferenceUpdate{Type: contracts.NotifySecurityAlert, Email: true}))
	if err != nil || len(out.Preferences) != len(kinds) {
		t.Fatalf("set: %+v, %v", out, err)
	}
	got = e.prefs(t)
	for typ, p := range got {
		if off := typ == contracts.NotifyMonthlySummary || typ == contracts.NotifySplitReminder; p.Email == off {
			t.Errorf("after switching off %+v", p)
		}
	}
	if _, err := e.m.Service().SetPreferences(t.Context(), ada, set(
		contracts.NotificationPreferenceUpdate{Type: contracts.NotifySplitReminder, Email: true})); err != nil {
		t.Fatal(err)
	}
	if !e.prefs(t)[contracts.NotifySplitReminder].Email || e.prefs(t)[contracts.NotifyMonthlySummary].Email {
		t.Error("an update changed a notice it didn't name")
	}
	if other, err := e.m.Service().Preferences(t.Context(), grace); err != nil || !other.Preferences[9].Email {
		t.Errorf("another user's preferences changed: %+v, %v", other, err)
	}
}

func TestSetPreferencesRejects(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	off := contracts.NotificationPreferenceUpdate{Type: contracts.NotifyMonthlySummary, Email: false}
	tests := []struct {
		name string
		in   contracts.UpdateNotificationPreferencesRequest
		want error
	}{
		{"nothing", set(), contracts.ErrInvalidInput},
		{"unknown type", set(off, contracts.NotificationPreferenceUpdate{Type: "birthday"}), contracts.ErrInvalidInput},
		{"named twice", set(off, off), contracts.ErrInvalidInput},
		{"too many", set(slices.Repeat([]contracts.NotificationPreferenceUpdate{off}, len(kinds)+1)...), contracts.ErrInvalidInput},
		{"a mandatory notice off", set(off, contracts.NotificationPreferenceUpdate{Type: contracts.NotifyTransferFailed}),
			contracts.ErrNotificationMandatory},
		{"a security notice off", set(contracts.NotificationPreferenceUpdate{Type: contracts.NotifySecurityAlert}),
			contracts.ErrNotificationMandatory},
	}
	for _, tt := range tests {
		if _, err := e.m.Service().SetPreferences(t.Context(), ada, tt.in); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.want)
		}
	}
	// A refused request changes nothing, not even its valid updates.
	if !e.prefs(t)[contracts.NotifyMonthlySummary].Email {
		t.Error("a refused request switched a notice off")
	}
}

// Switching a notice off stops its email but not its inbox entry; a
// mandatory notice is always emailed; a repeated event is sent once.
func TestPreferencesDecideEmails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if _, err := e.m.Service().SetPreferences(t.Context(), ada, set(
		contracts.NotificationPreferenceUpdate{Type: contracts.NotifyMonthlySummary, Email: false})); err != nil {
		t.Fatal(err)
	}
	notices := []contracts.Notification{
		{UserID: ada, Type: contracts.NotifyMonthlySummary, EventKey: "2026-11",
			Data: map[string]string{"month": "November 2026", "received_kobo": "1", "allocated_kobo": "1"}},
		{UserID: ada, Type: contracts.NotifySplitReminder, EventKey: "2026-12-25",
			Data: map[string]string{"date": "Friday 25 December"}},
		{UserID: ada, Type: contracts.NotifySecurityAlert, EventKey: "s-1", Data: map[string]string{"message": "x"}},
	}
	for range 2 {
		for _, n := range notices {
			if err := e.m.Notifier().Notify(t.Context(), n); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n, q := e.count(t, "notify.notifications"), e.count(t, "notify.email_outbox"); n != 3 || q != 2 {
		t.Errorf("notifications %d, emails %d; want 3 in the inbox and 2 emails", n, q)
	}
	var emailed []string
	rows, err := e.pool.Query(t.Context(), `SELECT n.type FROM notify.email_outbox o JOIN notify.notifications n ON n.id = o.notification_id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		emailed = append(emailed, s)
	}
	slices.Sort(emailed)
	if !slices.Equal(emailed, []string{"security_alert", "split_reminder"}) {
		t.Errorf("emailed %v", emailed)
	}
}

func TestHandlePreferences(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	rec := e.serve(t, http.MethodGet, "/v1/notifications/preferences", "ada")
	var got contracts.NotificationPreferencesResponse
	if err := json.Unmarshal(decode(t, rec).Data, &got); rec.Code != http.StatusOK || err != nil || len(got.Preferences) != len(kinds) {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	rec = e.serveBody(t, http.MethodPut, "/v1/notifications/preferences", "ada",
		`{"preferences":[{"type":"monthly_summary","email":false}]}`)
	if err := json.Unmarshal(decode(t, rec).Data, &got); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	byType := maps.Collect(func(yield func(contracts.NotificationType, bool) bool) {
		for _, p := range got.Preferences {
			if !yield(p.Type, p.Email) {
				return
			}
		}
	})
	if byType[contracts.NotifyMonthlySummary] || !byType[contracts.NotifySalaryReceived] {
		t.Errorf("after put %v", byType)
	}
	tests := []struct {
		method, body, token string
		code                int
		errCode             string
	}{
		{http.MethodPut, `{"preferences":[{"type":"security_alert","email":false}]}`, "ada", http.StatusUnprocessableEntity, "notification_mandatory"},
		{http.MethodPut, `{"preferences":[]}`, "ada", http.StatusBadRequest, "invalid_input"},
		{http.MethodPut, `{"preferences":[{"type":"monthly_summary","email":false}],"extra":1}`, "ada", http.StatusBadRequest, ""},
		{http.MethodPut, `{"preferences":[{"type":"monthly_summary","email":"no"}]}`, "ada", http.StatusBadRequest, ""},
		{http.MethodGet, "", "", http.StatusUnauthorized, "unauthenticated"},
		{http.MethodPut, `{"preferences":[{"type":"monthly_summary","email":true}]}`, "", http.StatusUnauthorized, "unauthenticated"},
	}
	for _, tt := range tests {
		rec := e.serveBody(t, tt.method, "/v1/notifications/preferences", tt.token, tt.body)
		env := decode(t, rec)
		if rec.Code != tt.code || env.Error == nil || (tt.errCode != "" && env.Error.Code != tt.errCode) {
			t.Errorf("%s %s: %d %s", tt.method, tt.body, rec.Code, rec.Body)
		}
	}
	if e.prefs(t)[contracts.NotifyMonthlySummary].Email {
		t.Error("a refused request switched monthly_summary back on")
	}
}
