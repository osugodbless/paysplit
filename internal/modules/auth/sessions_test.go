package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
	"github.com/osugodbless/paysplit/test/fakes"
)

const day = 24 * time.Hour

// login logs knownEmail in and forgets the events it made.
func (e *env) login(t *testing.T) contracts.TokenPair {
	t.Helper()
	got, err := e.svc.Login(t.Context(), knownEmail, rightPassword)
	if err != nil {
		t.Fatal(err)
	}
	*e.auditor = fakes.Auditor{}
	return got.Tokens
}

func (e *env) principal(t *testing.T, access string) (contracts.Principal, error) {
	t.Helper()
	return e.svc.VerifyAccessToken(t.Context(), access)
}

func TestLoginStartsSession(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.withVerifiedUser(t)
	got, err := e.svc.Login(t.Context(), knownEmail, rightPassword)
	if err != nil {
		t.Fatal(err)
	}
	p := got.Tokens
	if p.AccessToken == p.RefreshToken || !p.AccessExpiresAt.Equal(start.Add(accessTTL)) || !p.RefreshExpiresAt.Equal(start.Add(30*day)) {
		t.Errorf("tokens = %+v", p)
	}
	ss := e.store.allSessions()
	if len(ss) != 1 || ss[0].UserID != u.ID || ss[0].FamilyID == ss[0].ID ||
		string(ss[0].AccessHash) != string(hashToken(p.AccessToken)) || string(ss[0].RefreshHash) != string(hashToken(p.RefreshToken)) {
		t.Fatalf("sessions = %+v", ss)
	}
	for _, s := range ss {
		if strings.Contains(string(s.AccessHash)+string(s.RefreshHash), p.AccessToken) {
			t.Error("a token is stored in plain text")
		}
	}
	events := e.auditor.Events()
	if len(events) != 1 || events[0].Action != "auth.login" || events[0].ActorID != u.ID || events[0].EntityID != ss[0].FamilyID {
		t.Errorf("audit = %+v", events)
	}
}

func TestVerifyAccessToken(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		token   func(contracts.TokenPair) string
		after   time.Duration
		wantErr bool
	}{
		{"fresh", func(p contracts.TokenPair) string { return p.AccessToken }, 0, false},
		{"1ns before expiry", func(p contracts.TokenPair) string { return p.AccessToken }, accessTTL - time.Nanosecond, false},
		{"expired exactly at 15 minutes", func(p contracts.TokenPair) string { return p.AccessToken }, accessTTL, true},
		{"refresh token as access token", func(p contracts.TokenPair) string { return p.RefreshToken }, 0, true},
		{"unknown", func(contracts.TokenPair) string { return "tok-999" }, 0, true},
		{"empty", func(contracts.TokenPair) string { return "" }, 0, true},
		{"too long", func(contracts.TokenPair) string { return strings.Repeat("a", maxTokenLen+1) }, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			u := e.withVerifiedUser(t)
			pair := e.login(t)
			e.clock.Advance(tt.after)
			p, err := e.principal(t, tt.token(pair))
			if tt.wantErr {
				if err != contracts.ErrInvalidSession {
					t.Errorf("err = %v, want exactly ErrInvalidSession", err)
				}
				return
			}
			if err != nil || p.UserID != u.ID || p.Role != contracts.RoleUser || p.FamilyID != e.store.allSessions()[0].FamilyID {
				t.Errorf("principal = %+v, %v", p, err)
			}
		})
	}
}

func TestPrincipalCarriesCurrentRole(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	pair := e.login(t)
	e.store.mu.Lock()
	e.store.users[knownEmail].Role = contracts.RoleAdmin
	e.store.mu.Unlock()
	if p, err := e.principal(t, pair.AccessToken); err != nil || p.Role != contracts.RoleAdmin {
		t.Errorf("principal = %+v, %v; want the admin role", p, err)
	}
}

func TestRefreshRotates(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	first := e.login(t)
	e.clock.Advance(10 * time.Minute)
	second, err := e.svc.Refresh(t.Context(), " "+first.RefreshToken+" ")
	if err != nil {
		t.Fatal(err)
	}
	if second.RefreshToken == first.RefreshToken || second.AccessToken == first.AccessToken ||
		!second.AccessExpiresAt.Equal(start.Add(25*time.Minute)) || !second.RefreshExpiresAt.Equal(first.RefreshExpiresAt) {
		t.Errorf("second pair = %+v, first = %+v", second, first)
	}
	ss := e.store.allSessions()
	if len(ss) != 2 || ss[0].RotatedAt == nil || ss[1].RotatedAt != nil || ss[0].FamilyID != ss[1].FamilyID ||
		ss[0].ParentID != nil || ss[1].ParentID == nil || *ss[1].ParentID != ss[0].ID {
		t.Fatalf("sessions = %+v", ss)
	}
	if _, err := e.principal(t, first.AccessToken); err != contracts.ErrInvalidSession {
		t.Errorf("rotated access token = %v, want ErrInvalidSession", err)
	}
	if _, err := e.principal(t, second.AccessToken); err != nil {
		t.Errorf("new access token = %v", err)
	}
}

func TestRefreshNeverOutlivesLogin(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	pair := e.login(t)
	e.clock.Advance(30*day - 5*time.Minute)
	next, err := e.svc.Refresh(t.Context(), pair.RefreshToken)
	if err != nil || !next.AccessExpiresAt.Equal(start.Add(30*day)) {
		t.Fatalf("near the end: %+v, %v; want access capped at the login's end", next, err)
	}
	e.clock.Set(start.Add(30 * day))
	if _, err := e.svc.Refresh(t.Context(), next.RefreshToken); err != contracts.ErrInvalidSession {
		t.Errorf("at the login's end: %v, want ErrInvalidSession", err)
	}
}

func TestRefreshReuseRevokesFamily(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.withVerifiedUser(t)
	first := e.login(t)
	other := e.login(t) // a second device
	second, err := e.svc.Refresh(t.Context(), first.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	*e.auditor = fakes.Auditor{}
	e.clock.Advance(refreshGrace)

	if _, err := e.svc.Refresh(t.Context(), first.RefreshToken); err != contracts.ErrInvalidSession {
		t.Fatalf("reused refresh = %v, want ErrInvalidSession", err)
	}
	if _, err := e.principal(t, second.AccessToken); err != contracts.ErrInvalidSession {
		t.Errorf("newest access token after reuse = %v, want revoked", err)
	}
	if _, err := e.svc.Refresh(t.Context(), second.RefreshToken); err != contracts.ErrInvalidSession {
		t.Errorf("newest refresh token after reuse = %v, want revoked", err)
	}
	if _, err := e.principal(t, other.AccessToken); err != nil {
		t.Errorf("the other login was signed out too: %v", err)
	}
	events := e.auditor.Events()
	if len(events) != 1 || events[0].Action != "auth.refresh_token_reused" || events[0].ActorType != contracts.ActorAnonymous {
		t.Errorf("audit = %+v", events)
	}
	notes := e.notifier.Sent()
	if len(notes) != 1 || notes[0].Type != contracts.NotifySecurityAlert || notes[0].UserID != u.ID ||
		notes[0].Data["message"] != refreshReusedMessage {
		t.Errorf("notices = %+v, want one security alert", notes)
	}
}

func TestRefreshRejects(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	pair := e.login(t)
	if err := e.store.RevokeFamily(t.Context(), e.store.allSessions()[0].FamilyID, start); err != nil {
		t.Fatal(err)
	}
	*e.notifier = fakes.Notifier{}
	for name, token := range map[string]string{
		"revoked": pair.RefreshToken, "unknown": "tok-999", "too long": strings.Repeat("a", maxTokenLen+1),
	} {
		if _, err := e.svc.Refresh(t.Context(), token); err != contracts.ErrInvalidSession {
			t.Errorf("%s: %v, want ErrInvalidSession", name, err)
		}
	}
	if len(e.notifier.Sent()) != 0 {
		t.Error("a revoked token raised a reuse alert")
	}
	var ve *validator.Validator
	if _, err := e.svc.Refresh(t.Context(), "  "); !errors.As(err, &ve) || ve.Errors["refresh_token"] == "" {
		t.Errorf("blank: %v, want a refresh_token field error", err)
	}
}

func TestRefreshStoreFailure(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	pair := e.login(t)
	boom := errors.New("db down")
	e.store.err = boom
	if _, err := e.svc.Refresh(t.Context(), pair.RefreshToken); !errors.Is(err, boom) || errors.Is(err, contracts.ErrUnauthenticated) {
		t.Errorf("Refresh() = %v, want a server error wrapping %v", err, boom)
	}
}

func TestVerifyAccessTokenStoreFailure(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	pair := e.login(t)
	boom := errors.New("db down")
	e.store.err = boom
	if _, err := e.principal(t, pair.AccessToken); !errors.Is(err, boom) || errors.Is(err, contracts.ErrUnauthenticated) {
		t.Errorf("VerifyAccessToken() = %v, want a server error wrapping %v", err, boom)
	}
}

func TestLogoutEndsOneLogin(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.withVerifiedUser(t)
	first := e.login(t)
	rotated, err := e.svc.Refresh(t.Context(), first.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	other := e.login(t)
	p, err := e.principal(t, rotated.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Logout(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if _, err := e.principal(t, rotated.AccessToken); err != contracts.ErrInvalidSession {
		t.Errorf("logged-out access token = %v", err)
	}
	if _, err := e.svc.Refresh(t.Context(), rotated.RefreshToken); err != contracts.ErrInvalidSession {
		t.Errorf("logged-out refresh token = %v", err)
	}
	if _, err := e.principal(t, other.AccessToken); err != nil {
		t.Errorf("the other login = %v, want it still signed in", err)
	}
	events := e.auditor.Events()
	if last := events[len(events)-1]; last.Action != "auth.logout" || last.ActorID != u.ID || last.EntityID != p.FamilyID {
		t.Errorf("audit = %+v", events)
	}
}

func TestLogoutAllEndsEveryLogin(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.withVerifiedUser(t)
	a, b := e.login(t), e.login(t)

	// Another user's login is untouched.
	e.codes = []string{"222222"}
	in := validSignUp()
	in.Email = "grace@example.com"
	if err := e.svc.SignUp(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if err := verify(e, t, "grace@example.com", "222222"); err != nil {
		t.Fatal(err)
	}
	grace, err := e.svc.Login(t.Context(), "grace@example.com", rightPassword)
	if err != nil {
		t.Fatal(err)
	}

	p, _ := e.principal(t, a.AccessToken)
	if err := e.svc.LogoutAll(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	for name, tok := range map[string]string{"first": a.AccessToken, "second": b.AccessToken} {
		if _, err := e.principal(t, tok); err != contracts.ErrInvalidSession {
			t.Errorf("%s login = %v, want signed out", name, err)
		}
	}
	if _, err := e.principal(t, grace.Tokens.AccessToken); err != nil {
		t.Errorf("another user's login = %v", err)
	}
	events := e.auditor.Events()
	if last := events[len(events)-1]; last.Action != "auth.logout_all" || last.ActorID != u.ID {
		t.Errorf("audit = %+v", events)
	}
}

func TestRandomToken(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for range 100 {
		tok, err := randomToken()
		if err != nil || len(tok) != 43 || strings.ContainsAny(tok, "+/=") {
			t.Fatalf("randomToken() = %q, %v", tok, err)
		}
		seen[tok] = true
	}
	if len(seen) != 100 {
		t.Error("randomToken repeated a token")
	}
}

// lostRaceStore rotates the session between reading and rotating it, as a
// competing refresh would without the row lock.
type lostRaceStore struct{ *memStore }

func (s lostRaceStore) LockSessionByRefresh(ctx context.Context, h []byte) (*contracts.Session, error) {
	ss, err := s.memStore.LockSessionByRefresh(ctx, h)
	if err == nil {
		_ = s.MarkSessionRotated(ctx, ss.ID, start)
	}
	return ss, err
}

func TestRefreshLosingTheRotationIsInvalidSession(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	pair := e.login(t)
	e.svc.store = lostRaceStore{e.store}
	if _, err := e.svc.Refresh(t.Context(), pair.RefreshToken); err != contracts.ErrInvalidSession {
		t.Errorf("Refresh() = %v, want exactly ErrInvalidSession", err)
	}
	if n := len(e.store.allSessions()); n != 1 {
		t.Errorf("sessions = %d, want no new session", n)
	}
}

// deletedUserStore loses the user between finding a session's owner and
// locking it, as a concurrent account deletion would.
type deletedUserStore struct{ *memStore }

func (deletedUserStore) LockUser(context.Context, uuid.UUID) error { return contracts.ErrUserNotFound }

func TestRefreshAfterTheUserIsDeleted(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	pair := e.login(t)
	e.svc.store = deletedUserStore{e.store}
	if _, err := e.svc.Refresh(t.Context(), pair.RefreshToken); err != contracts.ErrInvalidSession {
		t.Errorf("Refresh() = %v, want exactly ErrInvalidSession", err)
	}
}

func TestRefreshGracePeriod(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// before runs after the first refresh and returns the token to retry.
		before    func(t *testing.T, e *env, login, first contracts.TokenPair) string
		wantRetry bool
	}{
		{"retry at once", func(_ *testing.T, _ *env, login, _ contracts.TokenPair) string {
			return login.RefreshToken
		}, true},
		{"retry 1ns before the grace ends", func(_ *testing.T, e *env, login, _ contracts.TokenPair) string {
			e.clock.Advance(refreshGrace - time.Nanosecond)
			return login.RefreshToken
		}, true},
		{"retry when the grace ends", func(_ *testing.T, e *env, login, _ contracts.TokenPair) string {
			e.clock.Advance(refreshGrace)
			return login.RefreshToken
		}, false},
		{"retry after a successful retry", func(t *testing.T, e *env, login, _ contracts.TokenPair) string {
			if _, err := e.svc.Refresh(t.Context(), login.RefreshToken); err != nil {
				t.Fatal(err)
			}
			return login.RefreshToken
		}, true},
		{"the replacement was already used", func(t *testing.T, e *env, login, first contracts.TokenPair) string {
			if _, err := e.svc.Refresh(t.Context(), first.RefreshToken); err != nil {
				t.Fatal(err)
			}
			return login.RefreshToken
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.withVerifiedUser(t)
			login := e.login(t)
			first, err := e.svc.Refresh(t.Context(), login.RefreshToken)
			if err != nil {
				t.Fatal(err)
			}
			token := tt.before(t, e, login, first)

			got, err := e.svc.Refresh(t.Context(), token)
			if !tt.wantRetry {
				if err != contracts.ErrInvalidSession {
					t.Fatalf("Refresh() = %v, want ErrInvalidSession", err)
				}
				if _, err := e.principal(t, first.AccessToken); err != contracts.ErrInvalidSession {
					t.Errorf("first refresh's token after reuse = %v, want revoked", err)
				}
				if len(e.notifier.Sent()) != 1 {
					t.Errorf("notices = %+v, want one security alert", e.notifier.Sent())
				}
				return
			}
			if err != nil {
				t.Fatalf("Refresh() = %v, want a new pair", err)
			}
			for name, access := range map[string]string{"retry": got.AccessToken, "first refresh": first.AccessToken} {
				if _, err := e.principal(t, access); err != nil {
					t.Errorf("%s access token = %v, want valid", name, err)
				}
			}
			if !got.RefreshExpiresAt.Equal(login.RefreshExpiresAt) {
				t.Errorf("login end moved to %v", got.RefreshExpiresAt)
			}
			if len(e.notifier.Sent()) != 0 {
				t.Errorf("a retry sent %+v", e.notifier.Sent())
			}
			if _, err := e.svc.Refresh(t.Context(), got.RefreshToken); err != nil {
				t.Errorf("refreshing the retry's token = %v", err)
			}
		})
	}
}
