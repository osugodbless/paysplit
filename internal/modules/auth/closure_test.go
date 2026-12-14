package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/test/fakes"
)

// blockerCheck reports the blockers it is given.
type blockerCheck struct {
	blockers []contracts.ClosureBlocker
	err      error
}

func (c blockerCheck) ClosureBlockers(context.Context, uuid.UUID) ([]contracts.ClosureBlocker, error) {
	return c.blockers, c.err
}

// recordingListener remembers each closure it hears about.
type recordingListener struct {
	mu     sync.Mutex
	closed []contracts.AccountClosure
	err    error
}

func (l *recordingListener) OnAccountClosed(_ context.Context, c contracts.AccountClosure) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return l.err
	}
	l.closed = append(l.closed, c)
	return nil
}

func (l *recordingListener) heard() []contracts.AccountClosure {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.closed)
}

var moneyLeft = contracts.ClosureBlocker{Code: contracts.BlockerMoneyLeft, Message: "₦5.00 is still held for you."}

func userPrincipal(u *contracts.User) contracts.Principal {
	return contracts.Principal{UserID: u.ID, Role: contracts.RoleUser}
}

func TestCloseAccount(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.withVerifiedUser(t)
	listener := &recordingListener{}
	e.svc.AddClosureListener(listener)
	e.svc.AddClosureCheck(blockerCheck{})
	pair := e.login(t)
	if err := e.svc.ForgotPassword(t.Context(), knownEmail); err != nil {
		t.Fatal(err)
	}
	if e.store.live(u.ID, contracts.TokenPasswordReset) == nil {
		t.Fatal("no reset code to end")
	}
	*e.notifier, *e.auditor = fakes.Notifier{}, fakes.Auditor{}

	if err := e.svc.CloseAccount(t.Context(), userPrincipal(u), contracts.CloseAccountInput{CurrentPassword: rightPassword}); err != nil {
		t.Fatal(err)
	}

	after, _ := e.store.GetUserByID(t.Context(), u.ID)
	if after.ClosedAt == nil || !after.ClosedAt.Equal(start) {
		t.Errorf("closed at %v, want %v", after.ClosedAt, start)
	}
	want := []contracts.AccountClosure{{UserID: u.ID, ActorType: contracts.ActorUser, ActorID: u.ID, At: start}}
	if got := listener.heard(); !slices.Equal(got, want) {
		t.Errorf("listeners heard %+v, want %+v", got, want)
	}
	for _, s := range e.store.allSessions() {
		if s.UserID == u.ID && s.RevokedAt == nil {
			t.Errorf("session %s is still live", s.ID)
		}
	}
	if e.store.live(u.ID, contracts.TokenPasswordReset) != nil {
		t.Error("the reset code is still live")
	}
	if got := actions(e.auditor); !slices.Equal(got, []string{"auth.account_closed"}) {
		t.Errorf("audit %v", got)
	}
	if sent := e.notifier.Sent(); len(sent) != 1 || sent[0].Type != contracts.NotifySecurityAlert ||
		sent[0].Data["message"] != accountClosedMessage {
		t.Errorf("sent %+v", sent)
	}

	// The account is closed for good: no sign-in, refresh, reset or second
	// closure. Only the right password learns why.
	if _, err := e.svc.Login(t.Context(), knownEmail, rightPassword); !errors.Is(err, contracts.ErrAccountClosed) {
		t.Errorf("login: %v", err)
	}
	if _, err := e.svc.Login(t.Context(), knownEmail, wrongPassword); !errors.Is(err, contracts.ErrInvalidCredentials) {
		t.Errorf("login with a wrong password: %v", err)
	}
	if _, err := e.svc.Refresh(t.Context(), pair.RefreshToken); !errors.Is(err, contracts.ErrInvalidSession) {
		t.Errorf("refresh: %v", err)
	}
	if err := e.svc.ForgotPassword(t.Context(), knownEmail); err != nil || e.store.live(u.ID, contracts.TokenPasswordReset) != nil {
		t.Errorf("forgot password sent a code: %v", err)
	}
	if err := e.svc.CloseAccount(t.Context(), userPrincipal(u), contracts.CloseAccountInput{CurrentPassword: rightPassword}); !errors.Is(err, contracts.ErrAccountClosed) {
		t.Errorf("closing twice: %v", err)
	}
	if len(listener.heard()) != 1 {
		t.Error("a second closure reached the listeners")
	}
}

func TestCloseAccountRefusals(t *testing.T) {
	t.Parallel()
	failing := errors.New("check failed")
	tests := []struct {
		name     string
		role     contracts.Role
		password string
		check    blockerCheck
		want     error  // matched with errors.Is, when set
		field    string // the field error expected, when set
	}{
		{"no password", contracts.RoleUser, "", blockerCheck{}, nil, "current_password"},
		{"wrong password", contracts.RoleUser, wrongPassword, blockerCheck{}, nil, "current_password"},
		{"money left", contracts.RoleUser, rightPassword, blockerCheck{blockers: []contracts.ClosureBlocker{moneyLeft}}, contracts.ErrAccountNotEmpty, ""},
		{"a check fails", contracts.RoleUser, rightPassword, blockerCheck{err: failing}, failing, ""},
		{"an admin session", contracts.RoleAdmin, rightPassword, blockerCheck{}, contracts.ErrForbidden, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			u := e.withVerifiedUser(t)
			e.svc.AddClosureCheck(tt.check)
			e.login(t)
			err := e.svc.CloseAccount(t.Context(), contracts.Principal{UserID: u.ID, Role: tt.role},
				contracts.CloseAccountInput{CurrentPassword: tt.password})
			switch {
			case tt.field != "" && fieldError(err, tt.field) == "":
				t.Errorf("err = %v, want a %s error", err, tt.field)
			case tt.want != nil && !errors.Is(err, tt.want):
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			after, _ := e.store.GetUserByID(t.Context(), u.ID)
			if after.ClosedAt != nil {
				t.Error("the account closed")
			}
			for _, s := range e.store.allSessions() {
				if s.RevokedAt != nil {
					t.Errorf("session %s was revoked", s.ID)
				}
			}
			if slices.Contains(actions(e.auditor), "auth.account_closed") {
				t.Error("a closure was audited")
			}
		})
	}
}

// Wrong passwords on a closure count toward the sign-in lockout.
func TestCloseAccountCountsTowardTheLockout(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.withVerifiedUser(t)
	p := userPrincipal(u)
	for i := range maxLoginFailures {
		if err := e.svc.CloseAccount(t.Context(), p, contracts.CloseAccountInput{CurrentPassword: wrongPassword}); fieldError(err, "current_password") == "" {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	if err := e.svc.CloseAccount(t.Context(), p, contracts.CloseAccountInput{CurrentPassword: rightPassword}); !errors.Is(err, contracts.ErrPasswordAttemptsLocked) {
		t.Errorf("locked: %v", err)
	}
	e.clock.Advance(lockoutDuration)
	if err := e.svc.CloseAccount(t.Context(), p, contracts.CloseAccountInput{CurrentPassword: rightPassword}); err != nil {
		t.Errorf("after the lockout: %v", err)
	}
}

func TestClosureStatus(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.withVerifiedUser(t)
	got, err := e.svc.ClosureStatus(t.Context(), userPrincipal(u))
	if err != nil || !got.CanClose || got.Blockers == nil || len(got.Blockers) != 0 {
		t.Errorf("no checks: %+v, %v", got, err)
	}
	pending := contracts.ClosureBlocker{Code: contracts.BlockerTransfersPending, Message: "1 transfer is on its way."}
	e.svc.AddClosureCheck(blockerCheck{blockers: []contracts.ClosureBlocker{moneyLeft}})
	e.svc.AddClosureCheck(blockerCheck{})
	e.svc.AddClosureCheck(blockerCheck{blockers: []contracts.ClosureBlocker{pending}})
	got, err = e.svc.ClosureStatus(t.Context(), userPrincipal(u))
	if err != nil || got.CanClose || !slices.Equal(got.Blockers, []contracts.ClosureBlocker{moneyLeft, pending}) {
		t.Errorf("blocked: %+v, %v", got, err)
	}
	if _, err := e.svc.ClosureStatus(t.Context(), contracts.Principal{UserID: u.ID, Role: contracts.RoleAdmin}); !errors.Is(err, contracts.ErrForbidden) {
		t.Errorf("admin: %v", err)
	}
}

func TestHandleCloseAccount(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	check := &blockerCheck{blockers: []contracts.ClosureBlocker{moneyLeft}}
	e.svc.AddClosureCheck(checkFunc(func() ([]contracts.ClosureBlocker, error) { return check.blockers, nil }))
	auth := "Bearer " + e.login(t).AccessToken

	rec := e.send(t, http.MethodGet, "/v1/me/closure", "", auth)
	var status struct {
		Data contracts.ClosureStatusResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil || rec.Code != http.StatusOK || status.Data.CanClose ||
		!slices.Equal(status.Data.Blockers, []contracts.ClosureBlocker{moneyLeft}) {
		t.Fatalf("status: %d %s", rec.Code, rec.Body)
	}
	code := func(rec *httptest.ResponseRecorder) (int, string) {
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
	if c, msg := code(e.send(t, http.MethodPost, "/v1/me/close", `{"current_password":"`+rightPassword+`"}`, auth)); c != http.StatusUnprocessableEntity || msg != "account_not_empty" {
		t.Errorf("blocked: %d %q", c, msg)
	}
	if c, msg := code(e.send(t, http.MethodPost, "/v1/me/close", `{}`, auth)); c != http.StatusBadRequest || msg != "invalid_input" {
		t.Errorf("no password: %d %q", c, msg)
	}
	check.blockers = nil
	if c, msg := code(e.send(t, http.MethodPost, "/v1/me/close", `{"current_password":"`+rightPassword+`"}`, auth)); c != http.StatusNoContent {
		t.Fatalf("close: %d %q", c, msg)
	}
	if c, _ := code(e.send(t, http.MethodGet, "/v1/me", "", auth)); c != http.StatusUnauthorized {
		t.Errorf("the session outlived the closure: %d", c)
	}
	if c, msg := code(e.post(t, "/v1/auth/login", `{"email":"`+knownEmail+`","password":"`+rightPassword+`"}`)); c != http.StatusForbidden || msg != "account_closed" {
		t.Errorf("login: %d %q", c, msg)
	}
}

type checkFunc func() ([]contracts.ClosureBlocker, error)

func (f checkFunc) ClosureBlockers(context.Context, uuid.UUID) ([]contracts.ClosureBlocker, error) {
	return f()
}
