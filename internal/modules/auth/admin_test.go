package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
	"github.com/osugodbless/paysplit/test/fakes"
)

const (
	adminEmail    = "grace@paysplit.test"
	adminPassword = "staple-orbit-lantern"
)

func validAdmin() contracts.CreateAdminInput {
	return contracts.CreateAdminInput{Email: " Grace@PaySplit.test ", FirstName: "Grace", LastName: "Hopper", Phone: "0803 123 4567", Password: adminPassword}
}

// withAdmin creates adminEmail and forgets the events that made.
func (e *env) withAdmin(t *testing.T) *contracts.User {
	t.Helper()
	u, err := e.svc.CreateAdmin(t.Context(), validAdmin())
	if err != nil {
		t.Fatal(err)
	}
	*e.auditor = fakes.Auditor{}
	return u
}

type tokens struct {
	Access, Refresh string
}

// signIn signs in at path and returns the tokens, or fails the test.
func (e *env) signIn(t *testing.T, path, email, password string) tokens {
	t.Helper()
	rec := e.post(t, path, `{"email":"`+email+`","password":"`+password+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("login at %s: %d %s", path, rec.Code, rec.Body)
	}
	var body struct {
		Data struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return tokens{body.Data.AccessToken, body.Data.RefreshToken}
}

func errorCode(t *testing.T, body []byte) string {
	t.Helper()
	var b struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &b)
	return b.Error.Code
}

func actorActions(e *env, actor contracts.ActorType) []string {
	var out []string
	for _, ev := range e.auditor.Events() {
		if ev.ActorType == actor {
			out = append(out, ev.Action)
		}
	}
	return out
}

func TestCreateAdmin(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u, err := e.svc.CreateAdmin(t.Context(), validAdmin())
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := e.store.GetUserByEmail(t.Context(), adminEmail)
	if stored.Role != contracts.RoleAdmin || stored.EmailVerifiedAt == nil || stored.Phone != "+2348031234567" ||
		stored.Country != "NG" || stored.FirstName != "Grace" || u.ID != stored.ID || stored.PasswordHash == adminPassword {
		t.Errorf("stored %+v", stored)
	}
	if got := actorActions(e, contracts.ActorSystem); len(got) != 1 || got[0] != "auth.admin_created" {
		t.Errorf("audit %v", got)
	}
	if _, err := e.svc.CreateAdmin(t.Context(), validAdmin()); !errors.Is(err, contracts.ErrUserAlreadyExists) {
		t.Errorf("second admin with the email: %v", err)
	}

	tests := []struct {
		name  string
		edit  func(*contracts.CreateAdminInput)
		field string
	}{
		{"bad email", func(in *contracts.CreateAdminInput) { in.Email = "grace" }, "email"},
		{"no first name", func(in *contracts.CreateAdminInput) { in.FirstName = " " }, "first_name"},
		{"no last name", func(in *contracts.CreateAdminInput) { in.LastName = "" }, "last_name"},
		{"bad phone", func(in *contracts.CreateAdminInput) { in.Phone = "12345" }, "phone"},
		{"short password", func(in *contracts.CreateAdminInput) { in.Password = "short" }, "password"},
		{"common password", func(in *contracts.CreateAdminInput) { in.Password = "contortionist" }, "password"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			in := validAdmin()
			tt.edit(&in)
			_, err := e.svc.CreateAdmin(t.Context(), in)
			var ve *validator.Validator
			if !errors.As(err, &ve) || ve.Errors[tt.field] == "" {
				t.Errorf("%v", err)
			}
			if e.store.count() != 0 {
				t.Error("an account was created")
			}
		})
	}
}

func TestLoginsDontCross(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	e.withAdmin(t)
	tests := []struct {
		name, path, email, password string
		want                        int
	}{
		{"admin at admin login", "/v1/admin/auth/login", adminEmail, adminPassword, http.StatusOK},
		{"customer at customer login", "/v1/auth/login", knownEmail, rightPassword, http.StatusOK},
		{"admin at customer login", "/v1/auth/login", adminEmail, adminPassword, http.StatusUnauthorized},
		{"customer at admin login", "/v1/admin/auth/login", knownEmail, rightPassword, http.StatusUnauthorized},
		{"admin with a wrong password", "/v1/admin/auth/login", adminEmail, wrongPassword, http.StatusUnauthorized},
		{"unknown email at admin login", "/v1/admin/auth/login", unknownEmail, rightPassword, http.StatusUnauthorized},
	}
	for _, tt := range tests {
		rec := e.post(t, tt.path, `{"email":"`+tt.email+`","password":"`+tt.password+`"}`)
		if rec.Code != tt.want {
			t.Errorf("%s: %d %s", tt.name, rec.Code, rec.Body)
		}
		if tt.want == http.StatusUnauthorized && errorCode(t, rec.Body.Bytes()) != "invalid_credentials" {
			t.Errorf("%s: %s", tt.name, rec.Body)
		}
	}
	if got := actorActions(e, contracts.ActorAdmin); len(got) != 1 || got[0] != "auth.login" {
		t.Errorf("admin audit %v", got)
	}
}

func TestCustomersCantReachAdminRoutes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	customer := e.signIn(t, "/v1/auth/login", knownEmail, rightPassword)
	routes := []struct{ method, path, body string }{
		{http.MethodGet, "/v1/admin/me", ""},
		{http.MethodPatch, "/v1/admin/me", `{"first_name":"Eve"}`},
		{http.MethodPost, "/v1/admin/auth/logout", ""},
		{http.MethodPost, "/v1/admin/auth/password/change", `{"current_password":"` + rightPassword + `","new_password":"staple-orbit-lantern","confirm_password":"staple-orbit-lantern"}`},
	}
	for _, r := range routes {
		if rec := e.send(t, r.method, r.path, r.body, "Bearer "+customer.Access); rec.Code != http.StatusForbidden ||
			errorCode(t, rec.Body.Bytes()) != "admin_required" {
			t.Errorf("customer %s %s: %d %s", r.method, r.path, rec.Code, rec.Body)
		}
		if rec := e.send(t, r.method, r.path, r.body, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("anonymous %s %s: %d", r.method, r.path, rec.Code)
		}
	}
	u, _ := e.store.GetUserByEmail(t.Context(), knownEmail)
	if u.FirstName != "Ada" || u.PasswordHash == "" {
		t.Error("a customer changed something through an admin route")
	}
	ok, _ := e.hasher.Verify(u.PasswordHash, rightPassword)
	if !ok {
		t.Error("the customer's password changed")
	}
}

func TestRefreshDoesntCross(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	e.withAdmin(t)
	customer := e.signIn(t, "/v1/auth/login", knownEmail, rightPassword)
	admin := e.signIn(t, "/v1/admin/auth/login", adminEmail, adminPassword)
	tests := []struct {
		name, path, token string
		want              int
	}{
		{"customer token at admin refresh", "/v1/admin/auth/refresh", customer.Refresh, http.StatusUnauthorized},
		{"admin token at customer refresh", "/v1/auth/refresh", admin.Refresh, http.StatusUnauthorized},
		{"admin token at admin refresh", "/v1/admin/auth/refresh", admin.Refresh, http.StatusOK},
		{"customer token at customer refresh", "/v1/auth/refresh", customer.Refresh, http.StatusOK},
	}
	for _, tt := range tests {
		if rec := e.post(t, tt.path, `{"refresh_token":"`+tt.token+`"}`); rec.Code != tt.want {
			t.Errorf("%s: %d %s", tt.name, rec.Code, rec.Body)
		}
	}
}

func TestAdminPasswordReset(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	e.withAdmin(t)
	sent := func() int { return len(e.notifier.Sent()) }

	// Neither forgot endpoint sends a code to the other kind of account.
	if rec := e.post(t, "/v1/admin/auth/password/forgot", `{"email":"`+knownEmail+`"}`); rec.Code != http.StatusAccepted || sent() != 0 {
		t.Fatalf("customer at admin forgot: %d, %d sent", rec.Code, sent())
	}
	if rec := e.post(t, "/v1/auth/password/forgot", `{"email":"`+adminEmail+`"}`); rec.Code != http.StatusAccepted || sent() != 0 {
		t.Fatalf("admin at customer forgot: %d, %d sent", rec.Code, sent())
	}
	if rec := e.post(t, "/v1/admin/auth/password/forgot", `{"email":"`+adminEmail+`"}`); rec.Code != http.StatusAccepted || sent() != 1 {
		t.Fatalf("admin forgot: %d, %d sent", rec.Code, sent())
	}
	reset := `{"email":"` + adminEmail + `","code":"` + firstCode + `","password":"fresh-quiet-harbour","confirm_password":"fresh-quiet-harbour"}`
	if rec := e.post(t, "/v1/auth/password/reset", reset); rec.Code != http.StatusBadRequest || errorCode(t, rec.Body.Bytes()) != "invalid_reset_code" {
		t.Fatalf("admin code at customer reset: %d %s", rec.Code, rec.Body)
	}
	if rec := e.post(t, "/v1/admin/auth/password/reset", reset); rec.Code != http.StatusOK {
		t.Fatalf("admin reset: %d %s", rec.Code, rec.Body)
	}
	e.signIn(t, "/v1/admin/auth/login", adminEmail, "fresh-quiet-harbour")
	if got := actorActions(e, contracts.ActorAdmin); len(got) < 1 || got[0] != "auth.password_reset" {
		t.Errorf("admin audit %v", got)
	}
}

func TestAdminProfile(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withAdmin(t)
	admin := e.signIn(t, "/v1/admin/auth/login", adminEmail, adminPassword)
	auth := "Bearer " + admin.Access

	rec := e.send(t, http.MethodGet, "/v1/admin/me", "", auth)
	var got struct {
		Data contracts.AdminProfileResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got.Data.Email != adminEmail || got.Data.Role != contracts.RoleAdmin || got.Data.Phone != "+234******4567" {
		t.Errorf("profile %+v", got.Data)
	}

	*e.auditor = fakes.Auditor{}
	rec = e.send(t, http.MethodPatch, "/v1/admin/me", `{"first_name":"Amazing","phone":"+234 805 555 0101","current_password":"`+adminPassword+`"}`, auth)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK ||
		got.Data.FirstName != "Amazing" || got.Data.LastName != "Hopper" || got.Data.Phone != "+234******0101" {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}
	ev := e.auditor.Events()
	if len(ev) != 1 || ev[0].ActorType != contracts.ActorAdmin || ev[0].Action != "auth.profile_updated" ||
		ev[0].Metadata["fields"] != "first_name,phone" {
		t.Errorf("audit %+v", ev)
	}

	for _, body := range []string{`{}`, `{"country":"NG"}`, `{"salary_day":5}`, `{"phone":"123"}`, `{"last_name":""}`} {
		if rec := e.send(t, http.MethodPatch, "/v1/admin/me", body, auth); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}

	*e.auditor = fakes.Auditor{}
	change := `{"current_password":"` + adminPassword + `","new_password":"fresh-quiet-harbour","confirm_password":"fresh-quiet-harbour"}`
	if rec := e.send(t, http.MethodPost, "/v1/admin/auth/password/change", change, auth); rec.Code != http.StatusNoContent {
		t.Fatalf("change password: %d %s", rec.Code, rec.Body)
	}
	if rec := e.send(t, http.MethodPost, "/v1/admin/auth/logout", "", auth); rec.Code != http.StatusNoContent {
		t.Fatalf("logout: %d %s", rec.Code, rec.Body)
	}
	if rec := e.send(t, http.MethodGet, "/v1/admin/me", "", auth); rec.Code != http.StatusUnauthorized {
		t.Errorf("after logout: %d", rec.Code)
	}
	if got := actorActions(e, contracts.ActorAdmin); len(got) != 2 || got[0] != "auth.password_changed" || got[1] != "auth.logout" {
		t.Errorf("admin audit %v", got)
	}
}
