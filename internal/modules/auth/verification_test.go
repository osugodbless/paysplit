package auth

import (
	"errors"
	"testing"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
	"github.com/osugodbless/paysplit/test/fakes"
)

const otherCode = "654321"

func verify(e *env, t *testing.T, email, code string) error {
	t.Helper()
	return e.svc.VerifyEmail(t.Context(), contracts.VerifyEmailInput{Email: email, Code: code})
}

func TestVerifyEmail(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.withUser(t)
	e.clock.Advance(time.Minute)
	if err := verify(e, t, "  ADA@Example.com ", " "+firstCode+" "); err != nil {
		t.Fatal(err)
	}

	got, _ := e.store.GetUserByEmail(t.Context(), knownEmail)
	now := start.Add(time.Minute)
	if got.EmailVerifiedAt == nil || !got.EmailVerifiedAt.Equal(now) || !got.UpdatedAt.Equal(now) {
		t.Errorf("user = %+v, want verified at %v", got, now)
	}
	if toks := e.store.allTokens(); toks[0].ConsumedAt == nil || !toks[0].ConsumedAt.Equal(now) {
		t.Errorf("token = %+v, want it consumed", toks[0])
	}
	notes := e.notifier.Sent()
	if len(notes) != 1 || notes[0].Type != contracts.NotifyWelcome || notes[0].UserID != u.ID || notes[0].EventKey != "email_verified" {
		t.Errorf("notices = %+v, want one welcome", notes)
	}
	events := e.auditor.Events()
	if len(events) != 1 || events[0].Action != "auth.email_verified" || events[0].ActorID != u.ID {
		t.Errorf("audit = %+v", events)
	}

	// Single use: the same code again fails, and changes nothing.
	if err := verify(e, t, knownEmail, firstCode); err != contracts.ErrInvalidVerificationCode {
		t.Errorf("reused code = %v, want ErrInvalidVerificationCode", err)
	}
	if len(e.notifier.Sent()) != 1 {
		t.Error("a reused code sent another welcome")
	}
}

// Every failure is the same error value, so callers can't tell them apart.
func TestVerifyEmailFailuresLookAlike(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		email, code   string
		after         time.Duration
		wantAttempts  int
		wantConsumed  bool
		wantNoToken   bool
		verifiedFirst bool
	}{
		{name: "wrong code", email: knownEmail, code: otherCode, wantAttempts: 1},
		{name: "unknown email", email: unknownEmail, code: firstCode},
		{name: "expired exactly at 15 minutes", email: knownEmail, code: firstCode, after: 15 * time.Minute, wantConsumed: true},
		{name: "expired long ago", email: knownEmail, code: firstCode, after: 48 * time.Hour, wantConsumed: true},
		{name: "already verified", email: knownEmail, code: firstCode, verifiedFirst: true, wantNoToken: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			if tt.verifiedFirst {
				e.withVerifiedUser(t)
			} else {
				e.withUser(t)
			}
			e.clock.Advance(tt.after)
			if err := verify(e, t, tt.email, tt.code); err != contracts.ErrInvalidVerificationCode {
				t.Fatalf("VerifyEmail() = %v, want exactly ErrInvalidVerificationCode", err)
			}
			tok := e.store.allTokens()[0]
			if !tt.wantNoToken && (tok.Attempts != tt.wantAttempts || (tok.ConsumedAt != nil) != tt.wantConsumed) {
				t.Errorf("token = %+v, want %d attempts, consumed %v", tok, tt.wantAttempts, tt.wantConsumed)
			}
			if got, _ := e.store.GetUserByEmail(t.Context(), knownEmail); !tt.verifiedFirst && got.EmailVerifiedAt != nil {
				t.Error("the email was verified")
			}
			if len(e.notifier.Sent()) != 0 {
				t.Errorf("notices = %+v, want none", e.notifier.Sent())
			}
		})
	}
}

func TestVerifyEmailJustBeforeExpiry(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withUser(t)
	e.clock.Advance(15*time.Minute - time.Nanosecond)
	if err := verify(e, t, knownEmail, firstCode); err != nil {
		t.Errorf("VerifyEmail(1ns before expiry) = %v", err)
	}
}

func TestVerifyEmailBurnsCodeAfterFiveWrongTries(t *testing.T) {
	t.Parallel()
	tests := []struct {
		wrong   int
		wantErr error
	}{
		{4, nil},
		{5, contracts.ErrInvalidVerificationCode},
	}
	for _, tt := range tests {
		e := newEnv(t)
		u := e.withUser(t)
		for range tt.wrong {
			if err := verify(e, t, knownEmail, otherCode); err != contracts.ErrInvalidVerificationCode {
				t.Fatalf("wrong code = %v", err)
			}
		}
		if err := verify(e, t, knownEmail, firstCode); err != tt.wantErr {
			t.Errorf("after %d wrong tries, right code = %v, want %v", tt.wrong, err, tt.wantErr)
		}
		burned := false
		for _, ev := range e.auditor.Events() {
			if ev.Action == "auth.verification_code_burned" && ev.EntityID == u.ID && ev.ActorType == contracts.ActorAnonymous {
				burned = true
			}
		}
		if burned != (tt.wrong >= maxCodeAttempts) {
			t.Errorf("after %d wrong tries: burn audited %v", tt.wrong, burned)
		}
	}
}

func TestVerifyEmailValidation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, email, code, field string
	}{
		{"blank email", " ", firstCode, "email"},
		{"blank code", knownEmail, "", "code"},
		{"five digits", knownEmail, "12345", "code"},
		{"seven digits", knownEmail, "1234567", "code"},
		{"letters", knownEmail, "12a456", "code"},
		{"non-ASCII digits", knownEmail, "١٢٣٤٥٦", "code"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.withUser(t)
			err := verify(e, t, tt.email, tt.code)
			var ve *validator.Validator
			if !errors.As(err, &ve) || ve.Errors[tt.field] == "" {
				t.Fatalf("VerifyEmail() = %v, want a field error for %s", err, tt.field)
			}
			if tok := e.store.allTokens()[0]; tok.Attempts != 0 {
				t.Error("a malformed code counted as an attempt")
			}
		})
	}
}

func TestVerifyEmailStoreFailure(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withUser(t)
	boom := errors.New("db down")
	e.store.err = boom
	err := verify(e, t, knownEmail, firstCode)
	if !errors.Is(err, boom) || errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("VerifyEmail() = %v, want a server error wrapping %v", err, boom)
	}
	if e.uow.Rollbacks() != 1 {
		t.Errorf("rollbacks = %d, want 1", e.uow.Rollbacks())
	}
}

func TestResendVerification(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.withUser(t)
	e.codes = []string{otherCode}
	e.clock.Advance(time.Minute)
	if err := e.svc.ResendVerification(t.Context(), " ADA@example.COM "); err != nil {
		t.Fatal(err)
	}

	toks := e.store.allTokens()
	if len(toks) != 2 || toks[0].ConsumedAt == nil || toks[1].ConsumedAt != nil ||
		!toks[1].ExpiresAt.Equal(start.Add(16*time.Minute)) {
		t.Fatalf("tokens = %+v, want the old one consumed and a new live one", toks)
	}
	notes := e.notifier.Sent()
	if len(notes) != 1 || notes[0].UserID != u.ID || notes[0].Data["code"] != otherCode || notes[0].EventKey != toks[1].ID.String() {
		t.Errorf("notices = %+v, want the new code", notes)
	}
	if err := verify(e, t, knownEmail, firstCode); err != contracts.ErrInvalidVerificationCode {
		t.Errorf("replaced code = %v, want ErrInvalidVerificationCode", err)
	}
	if err := verify(e, t, knownEmail, otherCode); err != nil {
		t.Errorf("new code = %v", err)
	}
}

func TestResendVerificationSendsNothing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		email  string
		setup  func(*env, *testing.T)
		after  time.Duration
		tokens int
	}{
		{"unknown email", unknownEmail, func(e *env, t *testing.T) { e.withUser(t) }, time.Hour, 1},
		{"verified email", knownEmail, func(e *env, t *testing.T) { e.withVerifiedUser(t) }, time.Hour, 1},
		{"within the cooldown", knownEmail, func(e *env, t *testing.T) { e.withUser(t) }, time.Minute - time.Nanosecond, 1},
		{"cooldown counts a burned code", knownEmail, func(e *env, t *testing.T) {
			e.withUser(t)
			for range maxCodeAttempts {
				_ = verify(e, t, knownEmail, otherCode)
			}
		}, 30 * time.Second, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			tt.setup(e, t)
			*e.notifier = fakes.Notifier{}
			e.clock.Advance(tt.after)
			if err := e.svc.ResendVerification(t.Context(), tt.email); err != nil {
				t.Fatalf("ResendVerification() = %v, want nil", err)
			}
			if n := len(e.store.allTokens()); n != tt.tokens {
				t.Errorf("tokens = %d, want %d", n, tt.tokens)
			}
			if notes := e.notifier.Sent(); len(notes) != 0 {
				t.Errorf("notices = %+v, want none", notes)
			}
		})
	}
}

func TestResendVerificationDailyCap(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withUser(t) // the signup code is the first of the day
	for i := 1; i < maxCodesPerDay+3; i++ {
		e.clock.Advance(resendCooldown)
		if err := e.svc.ResendVerification(t.Context(), knownEmail); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(e.store.allTokens()); n != maxCodesPerDay {
		t.Errorf("codes in a day = %d, want %d", n, maxCodesPerDay)
	}
	// A day after the first code, one more is allowed.
	e.clock.Set(start.Add(24*time.Hour + time.Nanosecond))
	if err := e.svc.ResendVerification(t.Context(), knownEmail); err != nil {
		t.Fatal(err)
	}
	if n := len(e.store.allTokens()); n != maxCodesPerDay+1 {
		t.Errorf("codes after a day = %d, want %d", n, maxCodesPerDay+1)
	}
}

func TestResendVerificationValidation(t *testing.T) {
	t.Parallel()
	for _, email := range []string{"", "  ", "not-an-email"} {
		var ve *validator.Validator
		if err := newEnv(t).svc.ResendVerification(t.Context(), email); !errors.As(err, &ve) || ve.Errors["email"] == "" {
			t.Errorf("ResendVerification(%q) = %v, want an email field error", email, err)
		}
	}
}

func TestRandomCode(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for range 200 {
		c, err := randomCode()
		if err != nil || !isCode(c) {
			t.Fatalf("randomCode() = %q, %v", c, err)
		}
		seen[c] = true
	}
	if len(seen) < 190 {
		t.Errorf("%d distinct codes in 200 draws", len(seen))
	}
}
