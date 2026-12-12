package httpx

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

type loginBody struct {
	Email  string `json:"email"`
	Amount int64  `json:"amount"`
}

func TestDecodeJSON(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		contentType string
		body        string
		wantStatus  int    // 0 means success
		wantCode    string // for errors
		wantMessage string // substring, for errors
	}{
		{"valid", "application/json", `{"email":"a@b.co","amount":500000}`, 0, "", ""},
		{"valid with charset", "application/json; charset=utf-8", `{"email":"a@b.co"}`, 0, "", ""},
		{"surrounding whitespace", "application/json", " \n{\"email\":\"a@b.co\"}\n ", 0, "", ""},
		{"missing content type", "", `{"email":"a@b.co"}`, 415, "unsupported_media_type", "application/json"},
		{"form content type", "application/x-www-form-urlencoded", `email=a`, 415, "unsupported_media_type", ""},
		{"text/plain", "text/plain", `{"email":"a@b.co"}`, 415, "unsupported_media_type", ""},
		{"empty body", "application/json", ``, 400, "malformed_body", "must not be empty"},
		{"syntax error", "application/json", `{"email":}`, 400, "malformed_body", "badly-formed JSON (at character"},
		{"truncated", "application/json", `{"email":"a`, 400, "malformed_body", "badly-formed JSON"},
		{"wrong type for field", "application/json", `{"amount":"5000"}`, 400, "malformed_body", `field "amount"`},
		{"wrong top-level type", "application/json", `["a"]`, 400, "malformed_body", "wrong JSON type"},
		{"unknown field", "application/json", `{"email":"a@b.co","admin":true}`, 400, "malformed_body", `unknown field "admin"`},
		{"two values", "application/json", `{"email":"a"}{"email":"b"}`, 400, "malformed_body", "single JSON value"},
		{"trailing garbage", "application/json", `{"email":"a"} x`, 400, "malformed_body", "single JSON value"},
		{"too large", "application/json", `{"email":"` + strings.Repeat("a", MaxBodyBytes) + `"}`, 413, "body_too_large", "1048576 bytes"},
		{"too large after first value", "application/json", `{"email":"a"}` + strings.Repeat(" ", MaxBodyBytes), 413, "body_too_large", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(tt.body))
			if tt.contentType != "" {
				req.Header.Set("Content-Type", tt.contentType)
			}
			var dst loginBody
			err := DecodeJSON(httptest.NewRecorder(), req, &dst)

			if tt.wantStatus == 0 {
				if err != nil {
					t.Fatalf("DecodeJSON() = %v", err)
				}
				if dst.Email != "a@b.co" {
					t.Errorf("decoded email = %q", dst.Email)
				}
				return
			}
			var be *bodyError
			if !errors.As(err, &be) {
				t.Fatalf("DecodeJSON() = %v (%T), want a *bodyError", err, err)
			}
			if be.status != tt.wantStatus || be.code != tt.wantCode {
				t.Errorf("got %d %s, want %d %s", be.status, be.code, tt.wantStatus, tt.wantCode)
			}
			if !strings.Contains(be.message, tt.wantMessage) {
				t.Errorf("message = %q, want it to contain %q", be.message, tt.wantMessage)
			}
			if !errors.Is(err, contracts.ErrInvalidInput) {
				t.Error("body errors must match contracts.ErrInvalidInput")
			}
			if got := ErrorStatus(err); got != tt.wantStatus {
				t.Errorf("ErrorStatus = %d, want %d", got, tt.wantStatus)
			}
		})
	}
}

// A non-pointer destination is our bug, not the client's: a 500, no panic.
func TestDecodeJSONNonPointerIsInternal(t *testing.T) {
	t.Parallel()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(`{"email":"a"}`))
	req.Header.Set("Content-Type", "application/json")
	err := DecodeJSON(httptest.NewRecorder(), req, loginBody{})
	if err == nil {
		t.Fatal("DecodeJSON(non-pointer) = nil")
	}
	if got := ErrorStatus(err); got != http.StatusInternalServerError {
		t.Errorf("ErrorStatus = %d, want 500", got)
	}
}

func TestReadBody(t *testing.T) {
	t.Parallel()
	exact := strings.Repeat("a", MaxBodyBytes)
	for _, tt := range []struct {
		name, body string
		tooLarge   bool
	}{
		{"keeps bytes exactly", " {\"a\": 1}\n", false},
		{"empty", "", false},
		{"at the limit", exact, false},
		{"over the limit", exact + "a", true},
	} {
		rec := httptest.NewRecorder()
		got, err := ReadBody(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(tt.body)))
		var be *bodyError
		if tt.tooLarge {
			if !errors.As(err, &be) || be.status != http.StatusRequestEntityTooLarge || !errors.Is(err, contracts.ErrInvalidInput) {
				t.Errorf("%s: %v", tt.name, err)
			}
			continue
		}
		if err != nil || string(got) != tt.body {
			t.Errorf("%s: %d bytes, %v", tt.name, len(got), err)
		}
	}
}
