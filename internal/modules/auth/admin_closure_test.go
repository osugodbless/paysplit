package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/test/fakes"
)

// reopenRecorder remembers each reopening it hears about.
type reopenRecorder struct {
	mu     sync.Mutex
	heard  []contracts.AccountClosure
	failed error
}

func (r *reopenRecorder) OnAccountReopened(_ context.Context, c contracts.AccountClosure) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failed != nil {
		return r.failed
	}
	r.heard = append(r.heard, c)
	return nil
}

func adminPrincipal(u *contracts.User) contracts.Principal {
	return contracts.Principal{UserID: u.ID, Role: contracts.RoleAdmin}
}

const closeReason = "Customer asked by phone; wallets hold money."

func action(password string) contracts.AdminAccountActionInput {
	return contracts.AdminAccountActionInput{Reason: "  " + closeReason + " ", CurrentPassword: password}
}

// An admin closes an account that still holds money, then reopens it.
func TestAdminCloseAndReopen(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.withVerifiedUser(t)
	admin := e.withAdmin(t)
	closures, reopens := &recordingListener{}, &reopenRecorder{}
	e.svc.AddClosureListener(closures)
	e.svc.AddReopenListener(reopens)
	e.svc.AddClosureCheck(blockerCheck{blockers: []contracts.ClosureBlocker{moneyLeft}})
	e.login(t)

	status, err := e.svc.AdminClosureStatus(t.Context(), adminPrincipal(admin), u.ID)
	if err != nil || status.Closed || status.ClosedAt != nil || status.UserID != u.ID ||
		!slices.Equal(status.Blockers, []contracts.ClosureBlocker{moneyLeft}) {
		t.Fatalf("before: %+v, %v", status, err)
	}
	if err := e.svc.AdminCloseAccount(t.Context(), adminPrincipal(admin), u.ID, action(adminPassword)); err != nil {
		t.Fatal(err)
	}
	want := contracts.AccountClosure{UserID: u.ID, ActorType: contracts.ActorAdmin, ActorID: admin.ID, At: start, Reason: closeReason}
	if got := closures.heard(); !slices.Equal(got, []contracts.AccountClosure{want}) {
		t.Errorf("closure listeners heard %+v", got)
	}
	for _, s := range e.store.allSessions() {
		if s.UserID == u.ID && s.RevokedAt == nil {
			t.Error("a session outlived the closure")
		}
	}
	if _, err := e.svc.Login(t.Context(), knownEmail, rightPassword); !errors.Is(err, contracts.ErrAccountClosed) {
		t.Errorf("login after closing: %v", err)
	}
	status, _ = e.svc.AdminClosureStatus(t.Context(), adminPrincipal(admin), u.ID)
	if !status.Closed || status.ClosedAt == nil || !status.ClosedAt.Equal(start) {
		t.Errorf("after closing: %+v", status)
	}
	if err := e.svc.AdminCloseAccount(t.Context(), adminPrincipal(admin), u.ID, action(adminPassword)); !errors.Is(err, contracts.ErrAccountAlreadyClosed) {
		t.Errorf("closing twice: %v", err)
	}

	if err := e.svc.AdminReopenAccount(t.Context(), adminPrincipal(admin), u.ID, action(adminPassword)); err != nil {
		t.Fatal(err)
	}
	if got := reopens.heard; !slices.Equal(got, []contracts.AccountClosure{want}) {
		t.Errorf("reopen listeners heard %+v", got)
	}
	if _, err := e.svc.Login(t.Context(), knownEmail, rightPassword); err != nil {
		t.Errorf("login after reopening: %v", err)
	}
	if err := e.svc.AdminReopenAccount(t.Context(), adminPrincipal(admin), u.ID, action(adminPassword)); !errors.Is(err, contracts.ErrAccountNotClosed) {
		t.Errorf("reopening an open account: %v", err)
	}

	var audited []string
	for _, ev := range e.auditor.Events() {
		if ev.Action == "auth.account_closed" || ev.Action == "auth.account_reopened" {
			if ev.ActorType != contracts.ActorAdmin || ev.ActorID != admin.ID || ev.EntityID != u.ID || ev.Metadata["reason"] != closeReason {
				t.Errorf("audit %+v", ev)
			}
			audited = append(audited, ev.Action)
		}
	}
	if !slices.Equal(audited, []string{"auth.account_closed", "auth.account_reopened"}) {
		t.Errorf("audited %v", audited)
	}
	var notes []string
	for _, n := range e.notifier.Sent() {
		if n.UserID == u.ID && n.Type == contracts.NotifySecurityAlert {
			notes = append(notes, n.Data["message"])
		}
	}
	if !slices.Contains(notes, accountForceClosedNote) || !slices.Contains(notes, accountReopenedNote) {
		t.Errorf("alerts %q", notes)
	}
}

func TestAdminAccountActionRefusals(t *testing.T) {
	t.Parallel()
	failing := errors.New("listener failed")
	tests := []struct {
		name   string
		target func(e *env, user, admin *contracts.User) uuid.UUID
		role   contracts.Role
		in     contracts.AdminAccountActionInput
		reopen bool
		fail   error
		want   error  // matched with errors.Is, when set
		field  string // the field error expected, when set
	}{
		{"no reason", self, contracts.RoleAdmin, contracts.AdminAccountActionInput{Reason: "  ", CurrentPassword: adminPassword}, false, nil, nil, "reason"},
		{"long reason", self, contracts.RoleAdmin, contracts.AdminAccountActionInput{Reason: strings.Repeat("é", maxReasonChars+1), CurrentPassword: adminPassword}, false, nil, nil, "reason"},
		{"no password", self, contracts.RoleAdmin, action(""), false, nil, nil, "current_password"},
		{"wrong password", self, contracts.RoleAdmin, action(wrongPassword), false, nil, nil, "current_password"},
		{"unknown user", func(*env, *contracts.User, *contracts.User) uuid.UUID { return uuid.Must(uuid.NewV7()) }, contracts.RoleAdmin, action(adminPassword), false, nil, contracts.ErrUserNotFound, ""},
		{"an admin", func(_ *env, _, a *contracts.User) uuid.UUID { return a.ID }, contracts.RoleAdmin, action(adminPassword), false, nil, contracts.ErrUserNotFound, ""},
		{"not an admin", self, contracts.RoleUser, action(adminPassword), false, nil, contracts.ErrAdminRequired, ""},
		{"a listener fails", self, contracts.RoleAdmin, action(adminPassword), false, failing, failing, ""},
		{"reopen an open account", self, contracts.RoleAdmin, action(adminPassword), true, nil, contracts.ErrAccountNotClosed, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			u := e.withVerifiedUser(t)
			admin := e.withAdmin(t)
			e.svc.AddClosureListener(&recordingListener{err: tt.fail})
			act := e.svc.AdminCloseAccount
			if tt.reopen {
				act = e.svc.AdminReopenAccount
			}
			err := act(t.Context(), contracts.Principal{UserID: admin.ID, Role: tt.role}, tt.target(e, u, admin), tt.in)
			switch {
			case tt.field != "" && fieldError(err, tt.field) == "":
				t.Errorf("err = %v, want a %s error", err, tt.field)
			case tt.want != nil && !errors.Is(err, tt.want):
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			if after, _ := e.store.GetUserByID(t.Context(), u.ID); after.ClosedAt != nil {
				t.Error("the account closed")
			}
			if slices.ContainsFunc(e.auditor.Events(), func(ev contracts.AuditEvent) bool { return ev.Action == "auth.account_closed" }) {
				t.Error("a closure was audited")
			}
		})
	}
}

func self(_ *env, u, _ *contracts.User) uuid.UUID { return u.ID }

// The admin's wrong passwords count toward the admin's own lockout.
func TestAdminAccountActionLockout(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.withVerifiedUser(t)
	admin := e.withAdmin(t)
	for range maxLoginFailures {
		if err := e.svc.AdminCloseAccount(t.Context(), adminPrincipal(admin), u.ID, action(wrongPassword)); fieldError(err, "current_password") == "" {
			t.Fatalf("err = %v", err)
		}
	}
	if err := e.svc.AdminCloseAccount(t.Context(), adminPrincipal(admin), u.ID, action(adminPassword)); !errors.Is(err, contracts.ErrPasswordAttemptsLocked) {
		t.Errorf("locked: %v", err)
	}
	if _, err := e.svc.AdminLogin(t.Context(), adminEmail, adminPassword); !errors.Is(err, contracts.ErrInvalidCredentials) {
		t.Errorf("admin login while locked: %v", err)
	}
	if n, _, _ := e.store.LoginFailures(t.Context(), u.ID); n != 0 {
		t.Errorf("the customer's count moved to %d", n)
	}
}

func TestHandleAdminAccountClosure(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.withVerifiedUser(t)
	e.withAdmin(t)
	*e.notifier = fakes.Notifier{}
	admin := "Bearer " + e.signIn(t, "/v1/admin/auth/login", adminEmail, adminPassword).Access
	user := "Bearer " + e.login(t).AccessToken
	path := "/v1/admin/users/" + u.ID.String()
	body := `{"reason":"` + closeReason + `","current_password":"` + adminPassword + `"}`
	call := func(method, path, body, auth string) (int, string) {
		rec := e.send(t, method, path, body, auth)
		var env struct {
			Error *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
		if env.Error == nil {
			return rec.Code, ""
		}
		return rec.Code, env.Error.Code
	}
	for _, tt := range []struct {
		method, path, body, auth string
		status                   int
		code                     string
	}{
		{http.MethodGet, path + "/closure", "", user, http.StatusForbidden, "admin_required"},
		{http.MethodPost, path + "/close", body, user, http.StatusForbidden, "admin_required"},
		{http.MethodGet, "/v1/admin/users/not-a-uuid/closure", "", admin, http.StatusNotFound, "user_not_found"},
		{http.MethodPost, path + "/reopen", body, admin, http.StatusConflict, "account_not_closed"},
		{http.MethodGet, path + "/closure", "", admin, http.StatusOK, ""},
		{http.MethodPost, path + "/close", body, admin, http.StatusNoContent, ""},
		{http.MethodGet, "/v1/me", "", user, http.StatusUnauthorized, "invalid_session"},
		{http.MethodPost, path + "/close", body, admin, http.StatusConflict, "account_already_closed"},
		{http.MethodPost, path + "/reopen", `{"reason":""}`, admin, http.StatusBadRequest, "invalid_input"},
		{http.MethodPost, path + "/reopen", body, admin, http.StatusNoContent, ""},
	} {
		if status, code := call(tt.method, tt.path, tt.body, tt.auth); status != tt.status || code != tt.code {
			t.Errorf("%s %s: %d %q, want %d %q", tt.method, tt.path, status, code, tt.status, tt.code)
		}
	}
	e.signIn(t, "/v1/auth/login", knownEmail, rightPassword)
}
