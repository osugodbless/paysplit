package auth

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

const signupBody = `{"first_name":"Ada","last_name":"Lovelace","email":"ada@example.com",` +
	`"password":"correct-horse-battery","confirm_password":"correct-horse-battery"}`

type envelope struct {
	Data  json.RawMessage  `json:"data"`
	Error *httpx.ErrorBody `json:"error"`
}

func decode(t *testing.T, b []byte) envelope {
	t.Helper()
	var env envelope
	if err := json.Unmarshal(b, &env); err != nil {
		t.Fatalf("body is not JSON: %q", b)
	}
	if (env.Data == nil) == (env.Error == nil) {
		t.Fatalf("want exactly one of data or error: %s", b)
	}
	return env
}

func TestHandleSignUpSameAnswerForNewAndTakenEmail(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	first := e.post(t, "/v1/auth/signup", signupBody)
	again := e.post(t, "/v1/auth/signup", strings.Replace(signupBody, "ada@example.com", "ADA@example.com", 1))

	if first.Code != http.StatusAccepted || again.Code != http.StatusAccepted {
		t.Fatalf("status: new %d, taken %d; want both 202 (%s)", first.Code, again.Code, again.Body)
	}
	if !bytes.Equal(first.Body.Bytes(), again.Body.Bytes()) || len(first.Header()) != len(again.Header()) {
		t.Errorf("responses differ:\nnew:   %v %s\ntaken: %v %s", first.Header(), first.Body, again.Header(), again.Body)
	}
	var data contracts.SignupResponse
	if err := json.Unmarshal(decode(t, first.Body.Bytes()).Data, &data); err != nil || data.Message != signupAccepted {
		t.Errorf("data = %+v, %v", data, err)
	}
	if first.Header().Get("Location") != "" || strings.Contains(first.Body.String(), "id") {
		t.Errorf("response reveals the account id: %v %s", first.Header(), first.Body)
	}
	if e.store.count() != 1 {
		t.Errorf("users = %d, want 1", e.store.count())
	}
}

func TestHandleSignUpErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, body string
		wantStatus int
		wantCode   string
		wantField  string
	}{
		{"mismatch", strings.Replace(signupBody, `"confirm_password":"correct-horse-battery"`, `"confirm_password":"other"`, 1), 400, "invalid_input", "confirm_password"},
		{"weak password", strings.ReplaceAll(signupBody, "correct-horse-battery", "password1"), 400, "invalid_input", "password"},
		{"invalid email", strings.Replace(signupBody, "ada@example.com", "not-an-email", 1), 400, "invalid_input", "email"},
		{"missing names", `{"email":"ada@example.com","password":"correct-horse-battery","confirm_password":"correct-horse-battery"}`, 400, "invalid_input", "first_name"},
		{"unknown field", strings.Replace(signupBody, "{", `{"admin":true,`, 1), 400, "malformed_body", ""},
		{"empty body", ``, 400, "malformed_body", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			rec := e.post(t, "/v1/auth/signup", tt.body)
			env := decode(t, rec.Body.Bytes())
			if rec.Code != tt.wantStatus || env.Error == nil || env.Error.Code != tt.wantCode {
				t.Fatalf("got %d %s, want %d %s", rec.Code, rec.Body, tt.wantStatus, tt.wantCode)
			}
			if tt.wantField != "" && env.Error.Fields[tt.wantField] == "" {
				t.Errorf("fields = %v, want a message for %s", env.Error.Fields, tt.wantField)
			}
			if strings.Contains(rec.Body.String(), "correct-horse-battery") {
				t.Error("the response echoes the password")
			}
			if e.store.count() != 0 {
				t.Error("a user was created on a failed signup")
			}
		})
	}
}

func TestOldRoutesAreGone(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/v1/users", "/v1/login"} {
		if rec := newEnv(t).post(t, path, signupBody); rec.Code != http.StatusNotFound {
			t.Errorf("POST %s = %d, want 404", path, rec.Code)
		}
	}
}

func TestHandleLogin(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	owner := e.withVerifiedUser(t)
	login := func(email, password string) (int, []byte) {
		rec := e.post(t, "/v1/auth/login", `{"email":"`+email+`","password":"`+password+`"}`)
		return rec.Code, rec.Body.Bytes()
	}

	status, body := login(knownEmail, rightPassword)
	var got contracts.LoginResponse
	if err := json.Unmarshal(decode(t, body).Data, &got); status != http.StatusOK || err != nil ||
		got.User.ID != owner.ID.String() || got.User.Role != contracts.RoleUser || got.User.FirstName != "Ada" ||
		got.TokenType != "Bearer" || got.AccessToken == "" || got.RefreshToken == "" ||
		!got.AccessExpiresAt.Equal(start.Add(15*time.Minute)) || !got.RefreshExpiresAt.Equal(start.Add(30*24*time.Hour)) {
		t.Errorf("right password: %d %s", status, body)
	}

	unknownStatus, unknownBody := login(unknownEmail, wrongPassword)
	wrongStatus, wrongBody := login(knownEmail, wrongPassword)
	if unknownStatus != http.StatusUnauthorized || wrongStatus != http.StatusUnauthorized || !bytes.Equal(unknownBody, wrongBody) {
		t.Errorf("unknown email %d %s; wrong password %d %s; want identical 401s", unknownStatus, unknownBody, wrongStatus, wrongBody)
	}
	if env := decode(t, wrongBody); env.Error.Code != "invalid_credentials" {
		t.Errorf("code = %q", env.Error.Code)
	}
}

func TestHandleVerifyEmail(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withUser(t)
	body := func(code string) string { return `{"email":"ada@example.com","code":"` + code + `"}` }

	wrong := e.post(t, "/v1/auth/verify-email", body(otherCode))
	unknown := e.post(t, "/v1/auth/verify-email", `{"email":"nobody@example.com","code":"123456"}`)
	if wrong.Code != http.StatusBadRequest || decode(t, wrong.Body.Bytes()).Error.Code != "invalid_verification_code" {
		t.Errorf("wrong code: %d %s", wrong.Code, wrong.Body)
	}
	if unknown.Code != wrong.Code || decode(t, unknown.Body.Bytes()).Error.Message != decode(t, wrong.Body.Bytes()).Error.Message {
		t.Errorf("unknown email %d %s and wrong code %d %s differ", unknown.Code, unknown.Body, wrong.Code, wrong.Body)
	}
	if bad := e.post(t, "/v1/auth/verify-email", body("12ab")); bad.Code != http.StatusBadRequest ||
		decode(t, bad.Body.Bytes()).Error.Fields["code"] == "" {
		t.Errorf("malformed code: %d %s", bad.Code, bad.Body)
	}

	ok := e.post(t, "/v1/auth/verify-email", body(firstCode))
	var data contracts.MessageResponse
	if err := json.Unmarshal(decode(t, ok.Body.Bytes()).Data, &data); ok.Code != http.StatusOK || err != nil || data.Message != emailVerified {
		t.Errorf("right code: %d %s", ok.Code, ok.Body)
	}
}

func TestHandleResendVerificationSameAnswerForEveryEmail(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withUser(t)
	e.clock.Advance(resendCooldown)
	unverified := e.post(t, "/v1/auth/resend-verification", `{"email":"ada@example.com"}`)
	unknown := e.post(t, "/v1/auth/resend-verification", `{"email":"nobody@example.com"}`)
	cooling := e.post(t, "/v1/auth/resend-verification", `{"email":"ada@example.com"}`)
	for name, rec := range map[string][]byte{"unknown": unknown.Body.Bytes(), "cooling down": cooling.Body.Bytes()} {
		if !bytes.Equal(rec, unverified.Body.Bytes()) {
			t.Errorf("%s: %s, want %s", name, rec, unverified.Body)
		}
	}
	if unverified.Code != http.StatusAccepted || unknown.Code != http.StatusAccepted || cooling.Code != http.StatusAccepted {
		t.Errorf("status: %d %d %d, want 202s", unverified.Code, unknown.Code, cooling.Code)
	}
	var data contracts.MessageResponse
	if err := json.Unmarshal(decode(t, unverified.Body.Bytes()).Data, &data); err != nil || data.Message != resendAccepted {
		t.Errorf("data = %+v, %v", data, err)
	}
	if len(e.store.allTokens()) != 2 {
		t.Errorf("tokens = %d, want the signup code and one resend", len(e.store.allTokens()))
	}
	if bad := e.post(t, "/v1/auth/resend-verification", `{"email":"nope"}`); bad.Code != http.StatusBadRequest {
		t.Errorf("invalid email: %d", bad.Code)
	}
}

func TestHandleLoginUnverified(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withUser(t)
	rec := e.post(t, "/v1/auth/login", `{"email":"ada@example.com","password":"correct-horse-battery"}`)
	if rec.Code != http.StatusForbidden || decode(t, rec.Body.Bytes()).Error.Code != "email_not_verified" {
		t.Errorf("login unverified: %d %s, want 403 email_not_verified", rec.Code, rec.Body)
	}
}

func loginTokens(t *testing.T, e *env) contracts.LoginResponse {
	t.Helper()
	rec := e.post(t, "/v1/auth/login", `{"email":"ada@example.com","password":"correct-horse-battery"}`)
	var got contracts.LoginResponse
	if err := json.Unmarshal(decode(t, rec.Body.Bytes()).Data, &got); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("login response may be cached")
	}
	return got
}

func TestHandleProtectedRoutesNeedABearerToken(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	tok := loginTokens(t, e)
	tests := []struct {
		name, header, wantCode, wantChallenge string
	}{
		{"no header", "", "unauthenticated", "Bearer"},
		{"basic scheme", "Basic YWRhOnB3", "unauthenticated", "Bearer"},
		{"no token", "Bearer ", "unauthenticated", "Bearer"},
		{"two tokens", "Bearer a b", "unauthenticated", "Bearer"},
		{"unknown token", "Bearer tok-999", "invalid_session", `Bearer error="invalid_token"`},
		{"refresh token", "Bearer " + tok.RefreshToken, "invalid_session", `Bearer error="invalid_token"`},
	}
	for _, route := range []string{"POST /v1/auth/logout", "POST /v1/auth/logout-all", "POST /v1/auth/password/change", "GET /v1/me", "PATCH /v1/me"} {
		method, path, _ := strings.Cut(route, " ")
		for _, tt := range tests {
			rec := e.send(t, method, path, "", tt.header)
			if rec.Code != http.StatusUnauthorized || decode(t, rec.Body.Bytes()).Error.Code != tt.wantCode ||
				rec.Header().Get("WWW-Authenticate") != tt.wantChallenge {
				t.Errorf("%s %s: %d %v %s", path, tt.name, rec.Code, rec.Header(), rec.Body)
			}
		}
	}
	// A lowercase scheme is accepted.
	if rec := e.postWith(t, "/v1/auth/logout", "", "bearer "+tok.AccessToken); rec.Code != http.StatusNoContent {
		t.Errorf("lowercase scheme: %d %s", rec.Code, rec.Body)
	}
}

func TestHandleRefresh(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	first := loginTokens(t, e)

	rec := e.post(t, "/v1/auth/refresh", `{"refresh_token":"`+first.RefreshToken+`"}`)
	var next contracts.TokenResponse
	if err := json.Unmarshal(decode(t, rec.Body.Bytes()).Data, &next); rec.Code != http.StatusOK || err != nil ||
		next.TokenType != "Bearer" || next.RefreshToken == first.RefreshToken || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("refresh: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	e.clock.Advance(refreshGrace)
	if again := e.post(t, "/v1/auth/refresh", `{"refresh_token":"`+first.RefreshToken+`"}`); again.Code != http.StatusUnauthorized ||
		decode(t, again.Body.Bytes()).Error.Code != "invalid_session" {
		t.Errorf("reused refresh: %d %s", again.Code, again.Body)
	}
	if blank := e.post(t, "/v1/auth/refresh", `{}`); blank.Code != http.StatusBadRequest {
		t.Errorf("blank refresh: %d", blank.Code)
	}
}

func TestHandleLogout(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	fresh := loginTokens(t, e)
	if out := e.postWith(t, "/v1/auth/logout", "", "Bearer "+fresh.AccessToken); out.Code != http.StatusNoContent || out.Body.Len() != 0 {
		t.Fatalf("logout: %d %s", out.Code, out.Body)
	}
	if again := e.postWith(t, "/v1/auth/logout", "", "Bearer "+fresh.AccessToken); again.Code != http.StatusUnauthorized {
		t.Errorf("logout with a revoked token: %d", again.Code)
	}

	a, b := loginTokens(t, e), loginTokens(t, e)
	if out := e.postWith(t, "/v1/auth/logout-all", "", "Bearer "+a.AccessToken); out.Code != http.StatusNoContent {
		t.Fatalf("logout-all: %d %s", out.Code, out.Body)
	}
	if rec := e.postWith(t, "/v1/auth/logout", "", "Bearer "+b.AccessToken); rec.Code != http.StatusUnauthorized {
		t.Errorf("other login after logout-all: %d", rec.Code)
	}
}

func TestHandleForgotPasswordSameAnswerForEveryEmail(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	known := e.post(t, "/v1/auth/password/forgot", `{"email":"ada@example.com"}`)
	unknown := e.post(t, "/v1/auth/password/forgot", `{"email":"nobody@example.com"}`)
	cooling := e.post(t, "/v1/auth/password/forgot", `{"email":"ada@example.com"}`)
	for name, rec := range map[string][]byte{"unknown": unknown.Body.Bytes(), "cooling down": cooling.Body.Bytes()} {
		if !bytes.Equal(rec, known.Body.Bytes()) {
			t.Errorf("%s: %s, want %s", name, rec, known.Body)
		}
	}
	var data contracts.MessageResponse
	if err := json.Unmarshal(decode(t, known.Body.Bytes()).Data, &data); known.Code != http.StatusAccepted || err != nil || data.Message != forgotAccepted {
		t.Errorf("known: %d %s", known.Code, known.Body)
	}
	if len(resetCodes(e.notifier)) != 1 {
		t.Errorf("reset codes sent = %d, want 1", len(resetCodes(e.notifier)))
	}
	if bad := e.post(t, "/v1/auth/password/forgot", `{"email":"nope"}`); bad.Code != http.StatusBadRequest ||
		decode(t, bad.Body.Bytes()).Error.Fields["email"] == "" {
		t.Errorf("invalid email: %d %s", bad.Code, bad.Body)
	}
}

func TestHandleResetPassword(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	e.codes = []string{"654321"}
	e.post(t, "/v1/auth/password/forgot", `{"email":"ada@example.com"}`)

	wrong := e.post(t, "/v1/auth/password/reset", `{"email":"ada@example.com","code":"000000","password":"new-horse-battery-staple","confirm_password":"new-horse-battery-staple"}`)
	unknown := e.post(t, "/v1/auth/password/reset", `{"email":"nobody@example.com","code":"654321","password":"new-horse-battery-staple","confirm_password":"new-horse-battery-staple"}`)
	for name, rec := range map[string]*httptest.ResponseRecorder{"wrong code": wrong, "unknown email": unknown} {
		if rec.Code != http.StatusBadRequest || decode(t, rec.Body.Bytes()).Error.Code != "invalid_reset_code" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	weak := e.post(t, "/v1/auth/password/reset", `{"email":"ada@example.com","code":"654321","password":"12345678","confirm_password":"12345678"}`)
	if weak.Code != http.StatusBadRequest || decode(t, weak.Body.Bytes()).Error.Fields["password"] != "Password is too common" {
		t.Errorf("weak password: %d %s", weak.Code, weak.Body)
	}
	ok := e.post(t, "/v1/auth/password/reset", `{"email":"ada@example.com","code":"654321","password":"new-horse-battery-staple","confirm_password":"new-horse-battery-staple"}`)
	var data contracts.MessageResponse
	if err := json.Unmarshal(decode(t, ok.Body.Bytes()).Data, &data); ok.Code != http.StatusOK || err != nil || data.Message != passwordWasReset {
		t.Fatalf("reset: %d %s", ok.Code, ok.Body)
	}
	if rec := e.post(t, "/v1/auth/login", `{"email":"ada@example.com","password":"new-horse-battery-staple"}`); rec.Code != http.StatusOK {
		t.Errorf("login with the new password: %d %s", rec.Code, rec.Body)
	}
}

func TestHandleChangePassword(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	tok := loginTokens(t, e)
	bearer := "Bearer " + tok.AccessToken
	wrong := e.postWith(t, "/v1/auth/password/change", `{"current_password":"wrong-horse-battery","new_password":"new-horse-battery-staple","confirm_password":"new-horse-battery-staple"}`, bearer)
	if wrong.Code != http.StatusBadRequest || decode(t, wrong.Body.Bytes()).Error.Fields["current_password"] != "Current password is incorrect" {
		t.Errorf("wrong current password: %d %s", wrong.Code, wrong.Body)
	}
	if rec := e.postWith(t, "/v1/auth/password/change", `{"current_password":`, bearer); rec.Code != http.StatusBadRequest {
		t.Errorf("malformed body: %d", rec.Code)
	}
	ok := e.postWith(t, "/v1/auth/password/change", `{"current_password":"correct-horse-battery","new_password":"new-horse-battery-staple","confirm_password":"new-horse-battery-staple"}`, bearer)
	if ok.Code != http.StatusNoContent || ok.Body.Len() != 0 {
		t.Fatalf("change: %d %s", ok.Code, ok.Body)
	}
	if rec := e.postWith(t, "/v1/auth/logout", "", bearer); rec.Code != http.StatusNoContent {
		t.Errorf("the caller was signed out by its own change: %d", rec.Code)
	}
}
