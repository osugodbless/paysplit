package auth

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"golang.org/x/crypto/bcrypt"
)

const (
	knownEmail    = "ada@example.com"
	rightPassword = "correct-horse-battery"
	wrongPassword = "wrong-horse-battery"
	unknownEmail  = "nobody@example.com"
)

// userStore is a fake contracts.AuthStore for login. Only GetUserByEmail is
// used; the embedded nil interface makes any other call panic loudly.
type userStore struct {
	contracts.AuthStore
	users map[string]*contracts.User
	err   error // returned by every lookup when set
}

func (s *userStore) GetUserByEmail(_ context.Context, email string) (*contracts.User, error) {
	if s.err != nil {
		return nil, s.err
	}
	u, ok := s.users[email]
	if !ok {
		return nil, contracts.ErrUserNotFound
	}
	return u, nil
}

func newStore(t *testing.T) *userStore {
	t.Helper()
	// MinCost keeps the test fast; the dummy hash's cost is pinned separately.
	hash, err := bcrypt.GenerateFromPassword([]byte(rightPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return &userStore{users: map[string]*contracts.User{
		knownEmail: {ID: uuid.Must(uuid.NewV7()), Email: knownEmail, PasswordHash: string(hash)},
	}}
}

// recordCompares wraps the service's compare and records every hash it is
// given.
func recordCompares(s *AuthService) *[]string {
	var hashes []string
	real := s.compare
	s.compare = func(hash, password []byte) error {
		hashes = append(hashes, string(hash))
		return real(hash, password)
	}
	return &hashes
}

func TestLoginUnknownEmailLooksLikeWrongPassword(t *testing.T) {
	t.Parallel()
	store := newStore(t)

	tests := []struct {
		name, email, password string
		wantHash              string // the hash Login must compare against
	}{
		{"unknown email", unknownEmail, wrongPassword, dummyHash},
		{"wrong password", knownEmail, wrongPassword, store.users[knownEmail].PasswordHash},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			svc := NewAuthService(store)
			compared := recordCompares(svc)

			user, err := svc.Login(t.Context(), tt.email, tt.password)

			if user != nil {
				t.Errorf("Login() user = %+v, want nil", user)
			}
			// The same value, not just the same kind: the caller cannot
			// tell the two cases apart by any means.
			if err != contracts.ErrInvalidCredentials {
				t.Errorf("Login() error = %v, want exactly contracts.ErrInvalidCredentials", err)
			}
			if errors.Is(err, contracts.ErrUserNotFound) {
				t.Error("Login() error matches ErrUserNotFound; it reveals the email is unknown")
			}
			if len(*compared) != 1 || (*compared)[0] != tt.wantHash {
				t.Errorf("compared against %q, want exactly one compare against %q", *compared, tt.wantHash)
			}
		})
	}
}

func TestLoginRightPassword(t *testing.T) {
	t.Parallel()
	store := newStore(t)

	// Email is normalized before the lookup.
	user, err := NewAuthService(store).Login(t.Context(), "  ADA@Example.com ", rightPassword)
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	if user.Email != knownEmail {
		t.Errorf("Login() email = %q, want %q", user.Email, knownEmail)
	}
}

func TestLoginStoreFailureIsNotABadLogin(t *testing.T) {
	t.Parallel()
	boom := errors.New("connection reset")
	store := &userStore{err: boom}

	_, err := NewAuthService(store).Login(t.Context(), knownEmail, rightPassword)

	if !errors.Is(err, boom) {
		t.Errorf("Login() error = %v, want it to wrap %v", err, boom)
	}
	if errors.Is(err, contracts.ErrInvalidCredentials) {
		t.Error("a failed lookup became invalid credentials; it must surface as a server error")
	}
}

// The dummy compare only hides timing if it does the same work as a real
// one: a valid hash (so bcrypt runs instead of failing fast) at the cost new
// hashes are made with.
func TestDummyHashMatchesRealHashes(t *testing.T) {
	t.Parallel()
	cost, err := bcrypt.Cost([]byte(dummyHash))
	if err != nil {
		t.Fatalf("dummyHash is not a valid bcrypt hash: %v", err)
	}
	if cost != bcrypt.DefaultCost {
		t.Errorf("dummyHash cost = %d, SignUp hashes at %d; timing would differ", cost, bcrypt.DefaultCost)
	}
	err = bcrypt.CompareHashAndPassword([]byte(dummyHash), []byte(wrongPassword))
	if !errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		t.Errorf("compare against dummyHash = %v, want a full compare that mismatches", err)
	}
}

func postLogin(t *testing.T, store contracts.AuthStore, email, password string) (int, []byte) {
	t.Helper()
	mux := http.NewServeMux()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	NewHandler(NewAuthService(store), httpx.NewResponder(logger)).RegisterAuthRoutes(mux)

	body := `{"email":"` + email + `","password":"` + password + `"}`
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func TestHandleLoginSameResponseForUnknownEmailAndWrongPassword(t *testing.T) {
	t.Parallel()
	store := newStore(t)

	unknownStatus, unknownBody := postLogin(t, store, unknownEmail, wrongPassword)
	wrongStatus, wrongBody := postLogin(t, store, knownEmail, wrongPassword)

	if unknownStatus != http.StatusUnauthorized || wrongStatus != http.StatusUnauthorized {
		t.Errorf("status: unknown email %d, wrong password %d; want both %d",
			unknownStatus, wrongStatus, http.StatusUnauthorized)
	}
	if !bytes.Equal(unknownBody, wrongBody) {
		t.Errorf("bodies differ:\nunknown email:  %s\nwrong password: %s", unknownBody, wrongBody)
	}
	if !bytes.Contains(wrongBody, []byte(`"code":"invalid_credentials"`)) {
		t.Errorf("body = %s, want code invalid_credentials", wrongBody)
	}
	if !bytes.Contains(wrongBody, []byte(contracts.ErrInvalidCredentials.Error())) {
		t.Errorf("body = %s, want the invalid credentials message", wrongBody)
	}
}

func TestHandleLoginStoreFailureIs500(t *testing.T) {
	t.Parallel()
	status, body := postLogin(t, &userStore{err: errors.New("connection reset")}, knownEmail, rightPassword)
	if status != http.StatusInternalServerError {
		t.Errorf("status = %d, want %d (body %s)", status, http.StatusInternalServerError, body)
	}
	if bytes.Contains(body, []byte("connection reset")) {
		t.Errorf("body leaks the internal error: %s", body)
	}
}
