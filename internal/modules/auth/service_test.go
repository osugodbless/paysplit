package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

func TestSignUpCreatesAccount(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := validSignUp()
	in.FirstName, in.LastName, in.Email = "  Ada ", " Lovelace  ", "  ADA@Example.com "
	if err := e.svc.SignUp(t.Context(), in); err != nil {
		t.Fatal(err)
	}

	u, err := e.store.GetUserByEmail(t.Context(), knownEmail)
	if err != nil {
		t.Fatal(err)
	}
	if u.FirstName != "Ada" || u.LastName != "Lovelace" || u.EmailVerifiedAt != nil || u.Role != contracts.RoleUser ||
		!u.CreatedAt.Equal(start) || !u.UpdatedAt.Equal(start) || u.ID == uuid.Nil {
		t.Errorf("user = %+v", u)
	}
	if ok, _ := e.hasher.Verify(u.PasswordHash, rightPassword); !ok || u.PasswordHash == rightPassword {
		t.Error("the stored hash doesn't verify the password")
	}

	toks := e.store.allTokens()
	if len(toks) != 1 || toks[0].UserID != u.ID || toks[0].Purpose != contracts.TokenEmailVerification ||
		toks[0].Attempts != 0 || toks[0].ConsumedAt != nil || !toks[0].CreatedAt.Equal(start) ||
		!toks[0].ExpiresAt.Equal(start.Add(15*time.Minute)) {
		t.Fatalf("tokens = %+v, want one live verification code", toks)
	}
	if string(toks[0].CodeHash) == firstCode || len(toks[0].CodeHash) != 32 {
		t.Error("the code is not stored as a SHA-256 hash")
	}
	notes := e.notifier.Sent()
	if len(notes) != 1 || notes[0].UserID != u.ID || notes[0].Type != contracts.NotifyEmailVerification ||
		notes[0].EventKey != toks[0].ID.String() || notes[0].Data["code"] != firstCode || notes[0].Data["minutes"] != "15" {
		t.Errorf("notices = %+v, want one verification code and no welcome yet", notes)
	}
	events := e.auditor.Events()
	if len(events) != 1 || events[0].Action != "auth.user_registered" || events[0].ActorType != contracts.ActorUser ||
		events[0].ActorID != u.ID || events[0].EntityID != u.ID {
		t.Errorf("audit = %+v", events)
	}
	if e.uow.Commits() != 1 {
		t.Errorf("commits = %d, want the account, code, notice and audit row in one transaction", e.uow.Commits())
	}
}

func TestSignUpTakenEmailAlertsOwnerOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	owner := e.withUser(t)
	hashesBefore, _, _ := e.hasher.counts()

	in := validSignUp()
	in.Email, in.FirstName = "Ada@EXAMPLE.com", "Mallory"
	in.Password, in.ConfirmPassword = "another-long-pass", "another-long-pass"
	if err := e.svc.SignUp(t.Context(), in); err != nil {
		t.Fatalf("SignUp(taken) = %v, want nil like a new signup", err)
	}

	if e.store.count() != 1 {
		t.Error("a second account was created")
	}
	if u, _ := e.store.GetUserByEmail(t.Context(), knownEmail); u.FirstName != "Ada" || u.PasswordHash != owner.PasswordHash {
		t.Error("the existing account was changed")
	}
	if h, _, _ := e.hasher.counts(); h != hashesBefore+1 {
		t.Error("a taken email skipped hashing, so it answers faster than a new one")
	}
	notes := e.notifier.Sent()
	if len(notes) != 1 || notes[0].UserID != owner.ID || notes[0].Type != contracts.NotifySecurityAlert ||
		notes[0].Data["message"] != takenEmailMessage {
		t.Errorf("notices = %+v, want one security alert to the owner", notes)
	}
	events := e.auditor.Events()
	if len(events) != 1 || events[0].Action != "auth.signup_email_taken" ||
		events[0].ActorType != contracts.ActorAnonymous || events[0].EntityID != owner.ID {
		t.Errorf("audit = %+v", events)
	}
}

func TestSignUpTakenEmailAlertsAtMostDaily(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withUser(t)
	for range 3 {
		if err := e.svc.SignUp(t.Context(), validSignUp()); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(e.notifier.Sent()); n != 1 {
		t.Errorf("same day: %d alerts, want 1", n)
	}
	e.clock.Advance(24 * time.Hour)
	if err := e.svc.SignUp(t.Context(), validSignUp()); err != nil {
		t.Fatal(err)
	}
	if n := len(e.notifier.Sent()); n != 2 {
		t.Errorf("next day: %d alerts, want 2", n)
	}
}

func TestSignUpValidation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		edit  func(*contracts.SignUpInput)
		field string
	}{
		{"no first name", func(in *contracts.SignUpInput) { in.FirstName = "  " }, "first_name"},
		{"no last name", func(in *contracts.SignUpInput) { in.LastName = "" }, "last_name"},
		{"first name too long", func(in *contracts.SignUpInput) { in.FirstName = strings.Repeat("é", 101) }, "first_name"},
		{"control character in name", func(in *contracts.SignUpInput) { in.LastName = "Love\x00lace" }, "last_name"},
		{"invalid UTF-8 in name", func(in *contracts.SignUpInput) { in.FirstName = "A\xffda" }, "first_name"},
		{"no email", func(in *contracts.SignUpInput) { in.Email = "" }, "email"},
		{"invalid email", func(in *contracts.SignUpInput) { in.Email = "ada.example.com" }, "email"},
		{"email too long", func(in *contracts.SignUpInput) { in.Email = strings.Repeat("a", 243) + "@example.com" }, "email"},
		{"weak password", func(in *contracts.SignUpInput) { in.Password, in.ConfirmPassword = "password", "password" }, "password"},
		{"short password", func(in *contracts.SignUpInput) { in.Password, in.ConfirmPassword = "kq7#vz2", "kq7#vz2" }, "password"},
		{"73-byte password", func(in *contracts.SignUpInput) {
			in.Password = strings.Repeat("k", 73)
			in.ConfirmPassword = in.Password
		}, "password"},
		{"password is the email", func(in *contracts.SignUpInput) { in.Password, in.ConfirmPassword = knownEmail, knownEmail }, "password"},
		{"no confirmation", func(in *contracts.SignUpInput) { in.ConfirmPassword = "" }, "confirm_password"},
		{"mismatch", func(in *contracts.SignUpInput) { in.ConfirmPassword = rightPassword + "!" }, "confirm_password"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			in := validSignUp()
			tt.edit(&in)
			err := e.svc.SignUp(t.Context(), in)

			var verr *validator.Validator
			if !errors.As(err, &verr) || !errors.Is(err, contracts.ErrInvalidInput) || verr.Errors[tt.field] == "" {
				t.Fatalf("SignUp() = %v, want a validation error on %s", err, tt.field)
			}
			if h, _, _ := e.hasher.counts(); h != 0 || e.store.count() != 0 || len(e.notifier.Sent()) != 0 {
				t.Error("an invalid signup did work")
			}
		})
	}
}

func TestSignUpReportsEveryProblem(t *testing.T) {
	t.Parallel()
	err := newEnv(t).svc.SignUp(t.Context(), contracts.SignUpInput{})
	var verr *validator.Validator
	if !errors.As(err, &verr) {
		t.Fatal(err)
	}
	for _, f := range []string{"first_name", "last_name", "email", "password", "confirm_password"} {
		if verr.Errors[f] == "" {
			t.Errorf("no message for %s: %v", f, verr.Errors)
		}
	}
}

func TestSignUpFailuresRollBack(t *testing.T) {
	t.Parallel()
	boom := errors.New("db down")
	tests := []struct {
		name  string
		setup func(*env)
	}{
		{"store", func(e *env) { e.store.err = boom }},
		{"notifier", func(e *env) { e.notifier.Err = boom }},
		{"auditor", func(e *env) { e.auditor.Err = boom }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			tt.setup(e)
			err := e.svc.SignUp(t.Context(), validSignUp())
			if !errors.Is(err, boom) || errors.Is(err, contracts.ErrInvalidInput) {
				t.Errorf("SignUp() = %v, want it to wrap %v", err, boom)
			}
			if e.uow.Rollbacks() != 1 || e.uow.Commits() != 0 {
				t.Errorf("commits %d, rollbacks %d; want one rollback", e.uow.Commits(), e.uow.Rollbacks())
			}
		})
	}
}

func TestSignUpOwnerVanishedIsNotNotFound(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withUser(t)
	e.store.lostOwner = true
	err := e.svc.SignUp(t.Context(), validSignUp())
	if err == nil || errors.Is(err, contracts.ErrNotFound) || errors.Is(err, contracts.ErrConflict) {
		t.Errorf("SignUp() = %v, want a plain server error that names no email state", err)
	}
}

func TestLoginUnknownEmailLooksLikeWrongPassword(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, email           string
		wantVerify, wantUnkwn int
	}{
		{"unknown email", unknownEmail, 0, 1},
		{"wrong password", knownEmail, 1, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.withUser(t)
			user, err := e.svc.Login(t.Context(), tt.email, wrongPassword)
			// The same value, so the two cases can't be told apart.
			if user != nil || err != contracts.ErrInvalidCredentials {
				t.Errorf("Login() = %v, %v; want exactly ErrInvalidCredentials", user, err)
			}
			if _, v, u := e.hasher.counts(); v != tt.wantVerify || u != tt.wantUnkwn {
				t.Errorf("verify %d, unknown-user %d; want %d, %d", v, u, tt.wantVerify, tt.wantUnkwn)
			}
		})
	}
}

func TestLogin(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	owner := e.withVerifiedUser(t)

	got, err := e.svc.Login(t.Context(), "  ADA@Example.com ", rightPassword)
	if err != nil || got.User.ID != owner.ID || got.Tokens.AccessToken == "" || got.Tokens.RefreshToken == "" {
		t.Fatalf("Login(right password) = %+v, %v", got, err)
	}
	if _, err := e.svc.Login(t.Context(), " ", ""); !errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("Login(blank) = %v, want ErrInvalidInput", err)
	}
	if _, err := e.svc.Login(t.Context(), knownEmail, strings.Repeat("x", 100)); err != contracts.ErrInvalidCredentials {
		t.Errorf("Login(over-long password) = %v", err)
	}

	boom := errors.New("connection reset")
	e.store.err = boom
	_, err = e.svc.Login(t.Context(), knownEmail, rightPassword)
	if !errors.Is(err, boom) || errors.Is(err, contracts.ErrInvalidCredentials) {
		t.Errorf("Login(store down) = %v, want a server error", err)
	}
}

func TestContactEmail(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	owner := e.withUser(t)
	d := &directory{store: e.store}
	if got, err := d.ContactEmail(t.Context(), owner.ID); err != nil || got != knownEmail {
		t.Errorf("ContactEmail(owner) = %q, %v", got, err)
	}
	if _, err := d.ContactEmail(t.Context(), uuid.Must(uuid.NewV7())); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("ContactEmail(unknown) = %v, want ErrNotFound", err)
	}
}

func TestLoginRefusesUnverifiedEmail(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withUser(t)
	user, err := e.svc.Login(t.Context(), knownEmail, rightPassword)
	if user != nil || err != contracts.ErrEmailNotVerified {
		t.Errorf("Login(unverified) = %v, %v; want ErrEmailNotVerified", user, err)
	}
	// A wrong password must not reveal that the account is unverified.
	if _, err := e.svc.Login(t.Context(), knownEmail, wrongPassword); err != contracts.ErrInvalidCredentials {
		t.Errorf("Login(unverified, wrong password) = %v, want ErrInvalidCredentials", err)
	}
}
