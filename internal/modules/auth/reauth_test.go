package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// withProfile gives the verified user a country and phone.
func (e *env) withProfile(t *testing.T) contracts.Principal {
	t.Helper()
	u := e.withVerifiedUser(t)
	p := contracts.Principal{UserID: u.ID}
	if _, err := e.svc.UpdateProfile(t.Context(), p, contracts.UpdateProfileInput{Country: ptr("NG"), Phone: ptr("08031234567")}); err != nil {
		t.Fatalf("first country and phone need no password: %v", err)
	}
	return p
}

func TestSensitiveProfileChangesNeedThePassword(t *testing.T) {
	t.Parallel()
	newPhone := contracts.UpdateProfileInput{Phone: ptr("0909 000 1111")}
	tests := []struct {
		name     string
		in       contracts.UpdateProfileInput
		password string
		field    string // the field error expected, or "" for success
	}{
		{"phone without the password", newPhone, "", "current_password"},
		{"phone with a wrong password", newPhone, wrongPassword, "current_password"},
		{"phone with the password", newPhone, rightPassword, ""},
		{"country and phone without the password", contracts.UpdateProfileInput{Country: ptr("NG"), Phone: ptr("09090001111")}, "", "current_password"},
		{"a name needs no password", contracts.UpdateProfileInput{FirstName: ptr("Augusta")}, "", ""},
		{"a salary day needs no password", contracts.UpdateProfileInput{SalaryDay: new(25)}, "", ""},
		{"the same phone needs no password", contracts.UpdateProfileInput{Phone: ptr("+234 803 123 4567")}, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			p := e.withProfile(t)
			before, _ := e.store.GetUserByID(t.Context(), p.UserID)
			tt.in.CurrentPassword = tt.password
			_, err := e.svc.UpdateProfile(t.Context(), p, tt.in)
			after, _ := e.store.GetUserByID(t.Context(), p.UserID)
			if tt.field == "" {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if fieldErrors(t, err)[tt.field] == "" {
				t.Errorf("err = %v, want a %s error", err, tt.field)
			}
			if after.Phone != before.Phone || after.Country != before.Country {
				t.Errorf("a refused change was saved: %s -> %s", before.Phone, after.Phone)
			}
		})
	}
}

// Wrong passwords on a sensitive change count toward the sign-in lockout,
// and once locked even the right password is refused, here and at login.
func TestReauthCountsTowardTheLockout(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	p := e.withProfile(t)
	change := func(password string) error {
		_, err := e.svc.UpdateProfile(t.Context(), p, contracts.UpdateProfileInput{Phone: ptr("09090001111"), CurrentPassword: password})
		return err
	}
	for i := range maxLoginFailures {
		if err := change(wrongPassword); fieldErrors(t, err)["current_password"] != "Current password is incorrect" {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	if err := change(rightPassword); !errors.Is(err, contracts.ErrPasswordAttemptsLocked) || !errors.Is(err, contracts.ErrRateLimited) {
		t.Errorf("locked, right password: %v", err)
	}
	if _, err := e.svc.Login(t.Context(), knownEmail, rightPassword); !errors.Is(err, contracts.ErrInvalidCredentials) {
		t.Errorf("login while locked: %v", err)
	}
	failed := slices.DeleteFunc(actions(e.auditor), func(a string) bool { return a != "auth.reauth_failed" })
	if len(failed) != maxLoginFailures {
		t.Errorf("%d auth.reauth_failed events, want %d", len(failed), maxLoginFailures)
	}
	if got := actions(e.auditor); !slices.Contains(got, "auth.account_locked") {
		t.Errorf("no lock recorded: %v", got)
	}
	if a := alerts(e.notifier); len(a) == 0 || a[len(a)-1].Data["message"] != lockedMessage {
		t.Errorf("no lock alert: %+v", a)
	}

	e.clock.Advance(lockoutDuration)
	if err := change(rightPassword); err != nil {
		t.Fatalf("after the lockout: %v", err)
	}
	if n, _, _ := e.store.LoginFailures(t.Context(), p.UserID); n != 0 {
		t.Errorf("failures after a right password = %d, want 0", n)
	}
}

// A right password clears earlier wrong ones, as at login.
func TestReauthResetsFailures(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	p := e.withProfile(t)
	for range maxLoginFailures - 1 {
		_, _ = e.svc.UpdateProfile(t.Context(), p, contracts.UpdateProfileInput{Phone: ptr("09090001111"), CurrentPassword: wrongPassword})
	}
	if _, err := e.svc.UpdateProfile(t.Context(), p, contracts.UpdateProfileInput{Phone: ptr("09090001111"), CurrentPassword: rightPassword}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.UpdateProfile(t.Context(), p, contracts.UpdateProfileInput{Phone: ptr("08031234567"), CurrentPassword: wrongPassword}); err == nil {
		t.Fatal("wrong password accepted")
	}
	if _, err := e.svc.Login(t.Context(), knownEmail, rightPassword); err != nil {
		t.Errorf("one wrong password after a reset locked the account: %v", err)
	}
}

func TestHandleSensitiveProfileChange(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withProfile(t)
	auth := "Bearer " + e.login(t).AccessToken
	patch := func(body string) (int, string) {
		rec := e.send(t, http.MethodPatch, "/v1/me", body, auth)
		var env struct {
			Error *struct {
				Code   string            `json:"code"`
				Fields map[string]string `json:"fields"`
			} `json:"error"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
		if env.Error == nil {
			return rec.Code, ""
		}
		if f := env.Error.Fields["current_password"]; f != "" {
			return rec.Code, f
		}
		return rec.Code, env.Error.Code
	}
	if code, msg := patch(`{"phone":"09090001111"}`); code != http.StatusBadRequest ||
		msg != "Enter your password to change your phone number or country" {
		t.Errorf("no password: %d %q", code, msg)
	}
	for range maxLoginFailures {
		if code, msg := patch(`{"phone":"09090001111","current_password":"` + wrongPassword + `"}`); code != http.StatusBadRequest ||
			msg != "Current password is incorrect" {
			t.Fatalf("wrong password: %d %q", code, msg)
		}
	}
	if code, msg := patch(`{"phone":"09090001111","current_password":"` + rightPassword + `"}`); code != http.StatusTooManyRequests ||
		msg != "too_many_password_attempts" {
		t.Errorf("locked: %d %q", code, msg)
	}
	// The lockout outlasts the access token, so sign in again after it.
	e.clock.Advance(lockoutDuration)
	auth = "Bearer " + e.login(t).AccessToken
	if code, msg := patch(`{"phone":"09090001111","current_password":"` + rightPassword + `"}`); code != http.StatusOK {
		t.Errorf("after the lockout: %d %q", code, msg)
	}
}

// Wrong current passwords on a password change count too.
func TestChangePasswordCountsTowardTheLockout(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	p := e.withProfile(t)
	in := contracts.ChangePasswordInput{CurrentPassword: wrongPassword, NewPassword: newPassword, ConfirmPassword: newPassword}
	for range maxLoginFailures {
		if err := e.svc.ChangePassword(t.Context(), p, in); fieldError(err, "current_password") == "" {
			t.Fatalf("err = %v", err)
		}
	}
	in.CurrentPassword = rightPassword
	if err := e.svc.ChangePassword(t.Context(), p, in); !errors.Is(err, contracts.ErrPasswordAttemptsLocked) {
		t.Errorf("locked: %v", err)
	}
	if _, err := e.svc.Login(t.Context(), knownEmail, newPassword); err == nil {
		t.Error("the password changed while locked")
	}
}
