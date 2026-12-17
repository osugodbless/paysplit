package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

type verifierFunc func(context.Context, string) (contracts.Principal, error)

func (f verifierFunc) VerifyAccessToken(ctx context.Context, token string) (contracts.Principal, error) {
	return f(ctx, token)
}

func TestRequireAuth(t *testing.T) {
	t.Parallel()
	want := contracts.Principal{UserID: uuid.New(), SessionID: uuid.New(), FamilyID: uuid.New(), Role: contracts.RoleAdmin}
	verifier := verifierFunc(func(_ context.Context, token string) (contracts.Principal, error) {
		switch token {
		case "good":
			return want, nil
		case "broken":
			return contracts.Principal{}, errors.New("db down")
		}
		return contracts.Principal{}, contracts.ErrInvalidSession
	})
	tests := []struct {
		name, header  string
		wantStatus    int
		wantCode      string
		wantChallenge string
	}{
		{"valid", "Bearer good", http.StatusOK, "", ""},
		{"lowercase scheme", "bearer good", http.StatusOK, "", ""},
		{"extra spaces around token", "Bearer  good ", http.StatusOK, "", ""},
		{"no header", "", http.StatusUnauthorized, "unauthenticated", "Bearer"},
		{"scheme only", "Bearer", http.StatusUnauthorized, "unauthenticated", "Bearer"},
		{"empty token", "Bearer   ", http.StatusUnauthorized, "unauthenticated", "Bearer"},
		{"basic", "Basic Z29vZA==", http.StatusUnauthorized, "unauthenticated", "Bearer"},
		{"token with a space", "Bearer go od", http.StatusUnauthorized, "unauthenticated", "Bearer"},
		{"bare token", "good", http.StatusUnauthorized, "unauthenticated", "Bearer"},
		{"invalid token", "Bearer nope", http.StatusUnauthorized, "invalid_session", `Bearer error="invalid_token"`},
		{"verifier fails", "Bearer broken", http.StatusInternalServerError, "internal_error", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res, _ := newTestResponder()
			var got contracts.Principal
			var reached bool
			h := RequireAuth(verifier, res)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reached = true
				got, _ = PrincipalFrom(r.Context())
			}))
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/x", nil)
			if tt.header != "" {
				req.Header.Set("Authorization", tt.header)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus || rec.Header().Get("WWW-Authenticate") != tt.wantChallenge {
				t.Fatalf("status %d, challenge %q; want %d, %q", rec.Code, rec.Header().Get("WWW-Authenticate"), tt.wantStatus, tt.wantChallenge)
			}
			if tt.wantStatus == http.StatusOK {
				if !reached || got != want {
					t.Errorf("principal = %+v, want %+v", got, want)
				}
				return
			}
			if reached {
				t.Error("the handler ran without a valid token")
			}
			var env envelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Error == nil || env.Error.Code != tt.wantCode {
				t.Errorf("body = %s, want code %q", rec.Body, tt.wantCode)
			}
			if strings.Contains(rec.Body.String(), "db down") {
				t.Error("the verifier's error leaked to the client")
			}
		})
	}
}

func TestPrincipalFromOutsideRequireAuth(t *testing.T) {
	t.Parallel()
	if p, ok := PrincipalFrom(context.Background()); ok || p != (contracts.Principal{}) {
		t.Errorf("PrincipalFrom(empty) = %+v, %v", p, ok)
	}
}

func TestRequireRole(t *testing.T) {
	t.Parallel()
	res := NewResponder(slog.New(slog.NewTextHandler(io.Discard, nil)))
	deny := contracts.NewError(contracts.ErrForbidden, "admin_required", "this needs an admin account")
	tests := []struct {
		name      string
		principal *contracts.Principal
		want      int
	}{
		{"admin", &contracts.Principal{Role: contracts.RoleAdmin}, http.StatusNoContent},
		{"user", &contracts.Principal{Role: contracts.RoleUser}, http.StatusForbidden},
		{"no role", &contracts.Principal{}, http.StatusForbidden},
		{"outside RequireAuth", nil, http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := RequireRole(contracts.RoleAdmin, deny, res)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			if tt.principal != nil {
				req = req.WithContext(context.WithValue(req.Context(), principalKey{}, *tt.principal))
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tt.want || tt.want == http.StatusForbidden && !strings.Contains(rec.Body.String(), `"admin_required"`) {
				t.Errorf("%d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestRequireCustomer(t *testing.T) {
	t.Parallel()
	res := NewResponder(slog.New(slog.NewTextHandler(io.Discard, nil)))
	verifier := verifierFunc(func(_ context.Context, token string) (contracts.Principal, error) {
		switch token {
		case "customer":
			return contracts.Principal{UserID: uuid.New(), Role: contracts.RoleUser}, nil
		case "admin":
			return contracts.Principal{UserID: uuid.New(), Role: contracts.RoleAdmin}, nil
		}
		return contracts.Principal{}, contracts.ErrInvalidSession
	})
	for _, tt := range []struct {
		auth string
		want int
		code string
	}{
		{"Bearer customer", http.StatusNoContent, ""},
		{"Bearer admin", http.StatusForbidden, `"customer_required"`},
		{"Bearer nope", http.StatusUnauthorized, `"invalid_session"`},
		{"", http.StatusUnauthorized, `"unauthenticated"`},
	} {
		reached := false
		h := RequireCustomer(verifier, res)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, _ := PrincipalFrom(r.Context())
			reached = p.Role == contracts.RoleUser
			w.WriteHeader(http.StatusNoContent)
		}))
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		if tt.auth != "" {
			req.Header.Set("Authorization", tt.auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tt.want || !strings.Contains(rec.Body.String(), tt.code) || reached != (tt.want == http.StatusNoContent) {
			t.Errorf("%q: %d %s, reached %v", tt.auth, rec.Code, rec.Body, reached)
		}
	}
}
