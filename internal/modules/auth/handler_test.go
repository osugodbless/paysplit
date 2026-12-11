package auth

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

// signupStore is a fake contracts.AuthStore for signup: it records created
// users and can refuse with createErr.
type signupStore struct {
	contracts.AuthStore
	created   []*contracts.User
	createErr error
}

func (s *signupStore) CreateUser(_ context.Context, u *contracts.User) error {
	if s.createErr != nil {
		return s.createErr
	}
	s.created = append(s.created, u)
	return nil
}

type testEnvelope struct {
	Data  *contracts.UserResponse `json:"data"`
	Error *httpx.ErrorBody        `json:"error"`
}

func serve(t *testing.T, store contracts.AuthStore, path, body string) (*httptest.ResponseRecorder, testEnvelope) {
	t.Helper()
	mux := http.NewServeMux()
	res := httpx.NewResponder(slog.New(slog.NewTextHandler(io.Discard, nil)))
	NewHandler(NewAuthService(store), res).RegisterAuthRoutes(mux)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	var env testEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("body is not JSON: %q", rec.Body.String())
	}
	if (env.Data == nil) == (env.Error == nil) {
		t.Fatalf("want exactly one of data or error, got %q", rec.Body.String())
	}
	return rec, env
}

func TestHandleSignUpCreated(t *testing.T) {
	t.Parallel()
	store := &signupStore{}
	rec, env := serve(t, store, "/v1/users", `{"email":" Ada@Example.com ","password":"correct-horse-battery"}`)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body)
	}
	if len(store.created) != 1 {
		t.Fatalf("created %d users, want 1", len(store.created))
	}
	id := store.created[0].ID.String()
	if got := rec.Header().Get("Location"); got != "/v1/users/"+id {
		t.Errorf("Location = %q, want /v1/users/%s", got, id)
	}
	if env.Data.ID != id || env.Data.Email != "ada@example.com" {
		t.Errorf("data = %+v", env.Data)
	}
	if strings.Contains(rec.Body.String(), "password") || strings.Contains(rec.Body.String(), "$2a$") {
		t.Errorf("response leaks the password or its hash: %s", rec.Body)
	}
}

func TestHandleSignUpErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		store      *signupStore
		body       string
		wantStatus int
		wantCode   string
		wantField  string
	}{
		{"duplicate email", &signupStore{createErr: contracts.ErrUserAlreadyExists}, `{"email":"ada@example.com","password":"correct-horse-battery"}`, 409, contracts.ErrUserAlreadyExists.Code(), ""},
		{"invalid email", &signupStore{}, `{"email":"not-an-email","password":"correct-horse-battery"}`, 400, "invalid_input", "email"},
		{"short password", &signupStore{}, `{"email":"ada@example.com","password":"short"}`, 400, "invalid_input", "password"},
		{"unknown field", &signupStore{}, `{"email":"ada@example.com","password":"correct-horse-battery","admin":true}`, 400, "malformed_body", ""},
		{"empty body", &signupStore{}, ``, 400, "malformed_body", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec, env := serve(t, tt.store, "/v1/users", tt.body)
			if rec.Code != tt.wantStatus || env.Error == nil || env.Error.Code != tt.wantCode {
				t.Fatalf("got %d %s, want %d %s", rec.Code, rec.Body, tt.wantStatus, tt.wantCode)
			}
			if tt.wantField != "" && env.Error.Fields[tt.wantField] == "" {
				t.Errorf("fields = %v, want a message for %s", env.Error.Fields, tt.wantField)
			}
			if len(tt.store.created) != 0 {
				t.Error("a user was created on a failed signup")
			}
		})
	}
}

func TestHandleLoginEnvelope(t *testing.T) {
	t.Parallel()
	store := newStore(t)

	rec, env := serve(t, store, "/v1/login", `{"email":"`+knownEmail+`","password":"`+rightPassword+`"}`)
	if rec.Code != http.StatusOK || env.Data == nil || env.Data.Email != knownEmail {
		t.Errorf("right password: %d %s", rec.Code, rec.Body)
	}

	rec, env = serve(t, store, "/v1/login", `{"email":"`+unknownEmail+`","password":"`+wrongPassword+`"}`)
	if rec.Code != http.StatusUnauthorized || env.Error.Code != "invalid_credentials" {
		t.Errorf("unknown email: %d %s", rec.Code, rec.Body)
	}

	rec, env = serve(t, &userStore{err: context.DeadlineExceeded}, "/v1/login", `{"email":"`+knownEmail+`","password":"`+rightPassword+`"}`)
	if rec.Code != http.StatusServiceUnavailable || env.Error.Code != "timeout" {
		t.Errorf("store timeout: %d %s", rec.Code, rec.Body)
	}
}
