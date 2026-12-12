package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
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
