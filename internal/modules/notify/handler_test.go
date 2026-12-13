package notify

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

// tokens maps bearer tokens to users: "ada" and "grace".
type tokens map[string]uuid.UUID

func (tk tokens) VerifyAccessToken(_ context.Context, token string) (contracts.Principal, error) {
	id, ok := tk[token]
	if !ok {
		return contracts.Principal{}, contracts.ErrInvalidSession
	}
	return contracts.Principal{UserID: id, Role: contracts.RoleUser}, nil
}

func (e env) serve(t *testing.T, method, target, token string) *httptest.ResponseRecorder {
	t.Helper()
	return e.serveBody(t, method, target, token, "")
}

func (e env) serveBody(t *testing.T, method, target, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	res := httpx.NewResponder(slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.m.Inbox(tokens{"ada": ada, "grace": grace}, res).RegisterRoutes(mux)
	req := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

type envelope struct {
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code   string            `json:"code"`
		Fields map[string]string `json:"fields"`
	} `json:"error"`
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) envelope {
	t.Helper()
	var env envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("body %q: %v", rec.Body, err)
	}
	return env
}

func TestHandleInboxNeedsASession(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, r := range []struct{ method, target string }{
		{http.MethodGet, "/v1/notifications"},
		{http.MethodPost, "/v1/notifications/" + uuid.NewString() + "/read"},
		{http.MethodPost, "/v1/notifications/read-all"},
	} {
		for _, token := range []string{"", "stolen"} {
			if rec := e.serve(t, r.method, r.target, token); rec.Code != http.StatusUnauthorized {
				t.Errorf("%s %s with %q: %d", r.method, r.target, token, rec.Code)
			}
		}
	}
}

func TestHandleList(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	rec := e.serve(t, http.MethodGet, "/v1/notifications", "ada")
	if rec.Code != http.StatusOK || rec.Body.String() != `{"data":{"notifications":[],"next_cursor":null,"unread_count":0}}`+"\n" {
		t.Errorf("empty inbox: %d %s", rec.Code, rec.Body)
	}

	older := e.seed(t, ada, contracts.NotifyWelcome, start, true)
	newer := e.seed(t, ada, contracts.NotifySecurityAlert, start.Add(time.Minute), false)
	e.seed(t, grace, contracts.NotifySecurityAlert, start, false)

	rec = e.serve(t, http.MethodGet, "/v1/notifications?limit=1", "ada")
	var page contracts.NotificationPage
	if err := json.Unmarshal(decode(t, rec).Data, &page); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("first page: %d %s", rec.Code, rec.Body)
	}
	if len(page.Notifications) != 1 || page.Notifications[0].ID != newer.String() || page.Notifications[0].ReadAt != nil ||
		page.Notifications[0].Type != contracts.NotifySecurityAlert || page.NextCursor == nil || page.UnreadCount != 1 {
		t.Fatalf("first page = %+v", page)
	}
	rec = e.serve(t, http.MethodGet, "/v1/notifications?limit=1&cursor="+*page.NextCursor, "ada")
	var second contracts.NotificationPage
	if err := json.Unmarshal(decode(t, rec).Data, &second); err != nil || len(second.Notifications) != 1 ||
		second.Notifications[0].ID != older.String() || second.Notifications[0].ReadAt == nil || second.NextCursor != nil {
		t.Errorf("second page: %d %s", rec.Code, rec.Body)
	}
	rec = e.serve(t, http.MethodGet, "/v1/notifications?unread=true", "ada")
	var unread contracts.NotificationPage
	if err := json.Unmarshal(decode(t, rec).Data, &unread); err != nil || len(unread.Notifications) != 1 || unread.Notifications[0].ID != newer.String() {
		t.Errorf("unread only: %s", rec.Body)
	}
}

func TestHandleListRejects(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for query, field := range map[string]string{
		"limit=0": "limit", "limit=101": "limit", "limit=ten": "limit", "limit=-5": "limit",
		"unread=maybe": "unread", "cursor=!!": "cursor",
	} {
		rec := e.serve(t, http.MethodGet, "/v1/notifications?"+query, "ada")
		env := decode(t, rec)
		msg := env.Error.Fields[field]
		if field == "limit" && msg != "Limit must be a whole number between 1 and 100" {
			t.Errorf("?%s: limit message %q differs", query, msg)
		}
		if rec.Code != http.StatusBadRequest || env.Error.Code != "invalid_input" || msg == "" {
			t.Errorf("?%s: %d %s, want a %s field error", query, rec.Code, rec.Body, field)
		}
	}
}

func TestHandleMarkRead(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	mine := e.seed(t, ada, contracts.NotifySecurityAlert, start, false)
	theirs := e.seed(t, grace, contracts.NotifySecurityAlert, start, false)

	if rec := e.serve(t, http.MethodPost, "/v1/notifications/"+mine.String()+"/read", "ada"); rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Errorf("mark mine: %d %s", rec.Code, rec.Body)
	}
	for name, target := range map[string]string{
		"another user's": "/v1/notifications/" + theirs.String() + "/read",
		"unknown":        "/v1/notifications/" + uuid.NewString() + "/read",
		"not a uuid":     "/v1/notifications/nope/read",
	} {
		rec := e.serve(t, http.MethodPost, target, "ada")
		if env := decode(t, rec); rec.Code != http.StatusNotFound || env.Error.Code != "notification_not_found" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if p, _ := e.m.Service().List(t.Context(), grace, ListInput{}); p.Unread != 1 {
		t.Error("ada marked grace's notification read")
	}
}

func TestHandleMarkAllRead(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seed(t, ada, contracts.NotifySecurityAlert, start, false)
	e.seed(t, ada, contracts.NotifyWelcome, start, false)
	e.seed(t, grace, contracts.NotifySecurityAlert, start, false)
	if rec := e.serve(t, http.MethodPost, "/v1/notifications/read-all", "ada"); rec.Code != http.StatusNoContent {
		t.Fatalf("read-all: %d %s", rec.Code, rec.Body)
	}
	if p, _ := e.m.Service().List(t.Context(), ada, ListInput{}); p.Unread != 0 {
		t.Errorf("ada unread = %d", p.Unread)
	}
	if p, _ := e.m.Service().List(t.Context(), grace, ListInput{}); p.Unread != 1 {
		t.Errorf("grace unread = %d", p.Unread)
	}
}
