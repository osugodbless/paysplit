package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/internal/platform/validator"
	"github.com/osugodbless/paysplit/test/fakes"
)

const newPassword = "new-horse-battery-staple"

// fromDevice returns a context carrying the user agent, as an HTTP request
// would.
func fromDevice(t *testing.T, userAgent string) context.Context {
	t.Helper()
	var ctx context.Context
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	req.Header.Set("User-Agent", userAgent)
	httpx.ClientInfo(0)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { ctx = r.Context() })).
		ServeHTTP(httptest.NewRecorder(), req)
	return ctx
}

func actions(a *fakes.Auditor) []string {
	var out []string
	for _, e := range a.Events() {
		out = append(out, e.Action)
	}
	return out
}

func alerts(n *fakes.Notifier) []contracts.Notification {
	var out []contracts.Notification
	for _, s := range n.Sent() {
		if s.Type == contracts.NotifySecurityAlert {
			out = append(out, s)
		}
	}
	return out
}

func fieldError(err error, field string) string {
	var v *validator.Validator
	if !errors.As(err, &v) {
		return ""
	}
	return v.Errors[field]
}

func TestLoginLockout(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	wrong := func() error {
		_, err := e.svc.Login(t.Context(), knownEmail, wrongPassword)
		return err
	}
	for i := range maxLoginFailures - 1 {
		if err := wrong(); err != contracts.ErrInvalidCredentials {
			t.Fatalf("failure %d = %v", i+1, err)
		}
	}
	// A success in between starts the count again.
	e.login(t)
	for range maxLoginFailures - 1 {
		_ = wrong()
	}
	if len(alerts(e.notifier)) != 0 {
		t.Fatalf("alerted before the lock: %+v", e.notifier.Sent())
	}
	if err := wrong(); err != contracts.ErrInvalidCredentials {
		t.Fatalf("locking failure = %v", err)
	}
	if a := alerts(e.notifier); len(a) != 1 || a[0].Data["message"] != lockedMessage {
		t.Errorf("lock alert = %+v", a)
	}
	if got := actions(e.auditor); got[len(got)-1] != "auth.account_locked" || got[len(got)-2] != "auth.login_failed" {
		t.Errorf("audit = %v", got)
	}

	sessions := len(e.store.allSessions())
	e.clock.Advance(lockoutDuration - time.Second)
	if _, err := e.svc.Login(t.Context(), knownEmail, rightPassword); err != contracts.ErrInvalidCredentials {
		t.Errorf("right password while locked = %v, want ErrInvalidCredentials", err)
	}
	if len(e.store.allSessions()) != sessions {
		t.Error("a locked login started a session")
	}
	e.clock.Advance(time.Second)
	if _, err := e.svc.Login(t.Context(), knownEmail, rightPassword); err != nil {
		t.Errorf("after the lockout = %v", err)
	}
	if n, until, _ := e.store.LoginFailures(t.Context(), e.mustUser(t).ID); n != 0 || until != nil {
		t.Errorf("after success: failures %d, locked until %v", n, until)
	}
}

func TestLockoutCountsUnverifiedAccounts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withUser(t)
	for range maxLoginFailures {
		_, _ = e.svc.Login(t.Context(), knownEmail, wrongPassword)
	}
	if _, err := e.svc.Login(t.Context(), knownEmail, rightPassword); err != contracts.ErrInvalidCredentials {
		t.Errorf("locked unverified account = %v, want ErrInvalidCredentials, not email_not_verified", err)
	}
}

func TestNewDeviceAlert(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	login := func(ua string) {
		t.Helper()
		if _, err := e.svc.Login(fromDevice(t, ua), knownEmail, rightPassword); err != nil {
			t.Fatal(err)
		}
	}
	login("Phone/1.0")
	login("Phone/1.0")
	if a := alerts(e.notifier); len(a) != 0 {
		t.Fatalf("first device alerted: %+v", a)
	}
	e.clock.Advance(time.Hour)
	login("Laptop/2.0")
	a := alerts(e.notifier)
	if len(a) != 1 || !strings.Contains(a[0].Data["message"], "Laptop/2.0") ||
		!strings.Contains(a[0].Data["message"], "2026-12-11 10:00 UTC") || !strings.HasPrefix(a[0].EventKey, "new_login:") {
		t.Fatalf("new device alert = %+v", a)
	}
	login("Laptop/2.0")
	if got := len(alerts(e.notifier)); got != 1 {
		t.Errorf("known device alerted again: %d alerts", got)
	}
	ss := e.store.allSessions()
	if ss[len(ss)-1].UserAgent != "Laptop/2.0" {
		t.Errorf("session user agent = %q", ss[len(ss)-1].UserAgent)
	}
}

func TestRefreshKeepsTheDevice(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	got, err := e.svc.Login(fromDevice(t, "Phone/1.0"), knownEmail, rightPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Refresh(t.Context(), got.Tokens.RefreshToken); err != nil {
		t.Fatal(err)
	}
	for _, s := range e.store.allSessions() {
		if s.UserAgent != "Phone/1.0" {
			t.Errorf("session %v user agent = %q", s.ID, s.UserAgent)
		}
	}
}

func (e *env) mustUser(t *testing.T) *contracts.User {
	t.Helper()
	u, err := e.store.GetUserByEmail(t.Context(), knownEmail)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func resetCodes(n *fakes.Notifier) []contracts.Notification {
	var out []contracts.Notification
	for _, s := range n.Sent() {
		if s.Type == contracts.NotifyPasswordReset {
			out = append(out, s)
		}
	}
	return out
}

func TestForgotPassword(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.withVerifiedUser(t)
	if err := e.svc.ForgotPassword(t.Context(), unknownEmail); err != nil || len(e.notifier.Sent()) != 0 {
		t.Fatalf("unknown email: %v, sent %+v", err, e.notifier.Sent())
	}
	if err := e.svc.ForgotPassword(t.Context(), " ADA@example.com "); err != nil {
		t.Fatal(err)
	}
	sent := resetCodes(e.notifier)
	if len(sent) != 1 || sent[0].UserID != u.ID || sent[0].Data["code"] != firstCode || sent[0].Data["minutes"] != "15" {
		t.Fatalf("reset notice = %+v", sent)
	}
	if err := e.svc.ForgotPassword(t.Context(), knownEmail); err != nil || len(resetCodes(e.notifier)) != 1 {
		t.Errorf("within a minute: %v, %d codes", err, len(resetCodes(e.notifier)))
	}
	e.clock.Advance(resendCooldown)
	if err := e.svc.ForgotPassword(t.Context(), knownEmail); err != nil || len(resetCodes(e.notifier)) != 2 {
		t.Errorf("after a minute: %v, %d codes", err, len(resetCodes(e.notifier)))
	}
	for _, email := range []string{"", "not-an-email"} {
		if err := e.svc.ForgotPassword(t.Context(), email); fieldError(err, "email") == "" {
			t.Errorf("ForgotPassword(%q) = %v, want an email field error", email, err)
		}
	}
}

func validReset(code string) contracts.ResetPasswordInput {
	return contracts.ResetPasswordInput{Email: knownEmail, Code: code, Password: newPassword, ConfirmPassword: newPassword}
}

func TestResetPassword(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withUser(t) // unverified: the reset code proves the email
	u := e.mustUser(t)
	// Lock the account and leave a session behind to see both cleared.
	for range maxLoginFailures {
		_, _ = e.svc.Login(t.Context(), knownEmail, wrongPassword)
	}
	_ = e.store.CreateSession(t.Context(), &contracts.Session{ID: u.ID, FamilyID: u.ID, UserID: u.ID, CreatedAt: start,
		AccessExpiresAt: start.Add(time.Hour), RefreshExpiresAt: start.Add(time.Hour)})
	e.codes = []string{"654321"}
	if err := e.svc.ForgotPassword(t.Context(), knownEmail); err != nil {
		t.Fatal(err)
	}
	*e.auditor, *e.notifier = fakes.Auditor{}, fakes.Notifier{}

	if err := e.svc.ResetPassword(t.Context(), validReset("654321")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Login(t.Context(), knownEmail, rightPassword); err != contracts.ErrInvalidCredentials {
		t.Errorf("old password = %v", err)
	}
	if _, err := e.svc.Login(t.Context(), knownEmail, newPassword); err != nil {
		t.Errorf("new password = %v (lock cleared, email verified)", err)
	}
	for _, s := range e.store.allSessions() {
		if s.ID == u.ID && s.RevokedAt == nil {
			t.Error("the old session survived the reset")
		}
	}
	if got := actions(e.auditor); len(got) == 0 || got[0] != "auth.password_reset" {
		t.Errorf("audit = %v", got)
	}
	if a := alerts(e.notifier); len(a) != 1 || a[0].Data["message"] != passwordResetMessage {
		t.Errorf("alerts = %+v", a)
	}
	if err := e.svc.ResetPassword(t.Context(), validReset("654321")); err != contracts.ErrInvalidResetCode {
		t.Errorf("reusing the code = %v", err)
	}
}

func TestResetPasswordRejects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(e *env)
		in    contracts.ResetPasswordInput
		want  error
		field string
	}{
		{name: "unknown email", in: contracts.ResetPasswordInput{Email: unknownEmail, Code: firstCode, Password: newPassword, ConfirmPassword: newPassword},
			want: contracts.ErrInvalidResetCode},
		{name: "wrong code", in: validReset("000000"), want: contracts.ErrInvalidResetCode},
		{name: "expired code", setup: func(e *env) { e.clock.Advance(codeTTL) }, in: validReset(firstCode), want: contracts.ErrInvalidResetCode},
		{name: "no code requested", setup: func(e *env) { e.store.tokens = nil }, in: validReset(firstCode), want: contracts.ErrInvalidResetCode},
		{name: "code not 6 digits", in: validReset("12345"), field: "code"},
		{name: "common password", in: contracts.ResetPasswordInput{Email: knownEmail, Code: firstCode, Password: "12345678", ConfirmPassword: "12345678"}, field: "password"},
		{name: "password is the email", in: contracts.ResetPasswordInput{Email: knownEmail, Code: firstCode, Password: knownEmail, ConfirmPassword: knownEmail}, field: "password"},
		{name: "mismatch", in: contracts.ResetPasswordInput{Email: knownEmail, Code: firstCode, Password: newPassword, ConfirmPassword: "other"}, field: "confirm_password"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.withVerifiedUser(t)
			if err := e.svc.ForgotPassword(t.Context(), knownEmail); err != nil {
				t.Fatal(err)
			}
			if tt.setup != nil {
				tt.setup(e)
			}
			err := e.svc.ResetPassword(t.Context(), tt.in)
			if tt.field != "" {
				if fieldError(err, tt.field) == "" {
					t.Errorf("err = %v, want a %s field error", err, tt.field)
				}
			} else if err != tt.want {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			if _, err := e.svc.Login(t.Context(), knownEmail, rightPassword); err != nil {
				t.Errorf("the old password stopped working: %v", err)
			}
		})
	}
}

func TestResetCodeBurnsAfterFiveWrongGuesses(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	if err := e.svc.ForgotPassword(t.Context(), knownEmail); err != nil {
		t.Fatal(err)
	}
	for range maxCodeAttempts {
		_ = e.svc.ResetPassword(t.Context(), validReset("000000"))
	}
	if err := e.svc.ResetPassword(t.Context(), validReset(firstCode)); err != contracts.ErrInvalidResetCode {
		t.Errorf("right code after five wrong = %v", err)
	}
	if got := actions(e.auditor); got[len(got)-1] != "auth.reset_code_burned" {
		t.Errorf("audit = %v", got)
	}
}

func TestCodesDoNotCrossPurposes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withUser(t) // holds a live verification code, firstCode
	if err := e.svc.ResetPassword(t.Context(), validReset(firstCode)); err != contracts.ErrInvalidResetCode {
		t.Errorf("verification code used as a reset code = %v", err)
	}
	e.codes = []string{"777777"}
	if err := e.svc.ForgotPassword(t.Context(), knownEmail); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.VerifyEmail(t.Context(), contracts.VerifyEmailInput{Email: knownEmail, Code: "777777"}); err != contracts.ErrInvalidVerificationCode {
		t.Errorf("reset code used to verify = %v", err)
	}
	if err := e.svc.VerifyEmail(t.Context(), contracts.VerifyEmailInput{Email: knownEmail, Code: firstCode}); err != nil {
		t.Errorf("a reset request replaced the verification code: %v", err)
	}
}

func TestChangePassword(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.withVerifiedUser(t)
	mine := e.login(t)
	other := e.login(t)
	p, err := e.principal(t, mine.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	*e.notifier = fakes.Notifier{}
	err = e.svc.ChangePassword(t.Context(), p, contracts.ChangePasswordInput{
		CurrentPassword: rightPassword, NewPassword: newPassword, ConfirmPassword: newPassword})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.principal(t, mine.AccessToken); err != nil {
		t.Errorf("the caller's login = %v, want it kept", err)
	}
	if _, err := e.principal(t, other.AccessToken); err != contracts.ErrInvalidSession {
		t.Errorf("the other login = %v, want it ended", err)
	}
	if _, err := e.svc.Login(t.Context(), knownEmail, newPassword); err != nil {
		t.Errorf("new password = %v", err)
	}
	if got := actions(e.auditor); got[0] != "auth.password_changed" || e.auditor.Events()[0].ActorID != u.ID {
		t.Errorf("audit = %v", got)
	}
	if a := alerts(e.notifier); len(a) != 1 || a[0].Data["message"] != passwordChangedMessage {
		t.Errorf("alerts = %+v", a)
	}
}

func TestChangePasswordRejects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		in    contracts.ChangePasswordInput
		field string
	}{
		{"wrong current password", contracts.ChangePasswordInput{CurrentPassword: wrongPassword, NewPassword: newPassword, ConfirmPassword: newPassword}, "current_password"},
		{"no current password", contracts.ChangePasswordInput{NewPassword: newPassword, ConfirmPassword: newPassword}, "current_password"},
		{"same as current", contracts.ChangePasswordInput{CurrentPassword: rightPassword, NewPassword: rightPassword, ConfirmPassword: rightPassword}, "new_password"},
		{"too short", contracts.ChangePasswordInput{CurrentPassword: rightPassword, NewPassword: "short", ConfirmPassword: "short"}, "new_password"},
		{"mismatch", contracts.ChangePasswordInput{CurrentPassword: rightPassword, NewPassword: newPassword, ConfirmPassword: "nope"}, "confirm_password"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.withVerifiedUser(t)
			p, err := e.principal(t, e.login(t).AccessToken)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.svc.ChangePassword(t.Context(), p, tt.in); fieldError(err, tt.field) == "" || !errors.Is(err, contracts.ErrInvalidInput) {
				t.Errorf("err = %v, want a %s field error", err, tt.field)
			}
			if _, err := e.svc.Login(t.Context(), knownEmail, rightPassword); err != nil {
				t.Errorf("the password changed anyway: %v", err)
			}
		})
	}
}
