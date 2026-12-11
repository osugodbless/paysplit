package mailer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func testResend(t *testing.T, h http.HandlerFunc) *Resend {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	r := NewResend("re_test_key", "PaySplit <no-reply@example.com>")
	r.baseURL = srv.URL
	return r
}

var email = contracts.Email{To: "ada@example.com", Subject: "Salary received", Text: "We received ₦1.00.", IdempotencyKey: "0193f0a2-7c1e-7b55-9d2a-000000000001"}

func TestResendSendsTheDocumentedRequest(t *testing.T) {
	t.Parallel()
	var got *http.Request
	var body map[string]any
	r := testResend(t, func(w http.ResponseWriter, req *http.Request) {
		got = req
		raw, _ := io.ReadAll(req.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("body is not JSON: %s", raw)
		}
		_, _ = io.WriteString(w, `{"id":"49a3999c-0ce1-4ea6-ab68-afcd6dc2e794"}`)
	})
	if err := r.Send(t.Context(), email); err != nil {
		t.Fatal(err)
	}
	checks := map[string][2]string{
		"method":          {got.Method, http.MethodPost},
		"path":            {got.URL.Path, "/emails"},
		"authorization":   {got.Header.Get("Authorization"), "Bearer re_test_key"},
		"content type":    {got.Header.Get("Content-Type"), "application/json"},
		"user agent":      {got.Header.Get("User-Agent"), "paysplit"},
		"idempotency key": {got.Header.Get("Idempotency-Key"), email.IdempotencyKey},
	}
	for name, c := range checks {
		if c[0] != c[1] {
			t.Errorf("%s = %q, want %q", name, c[0], c[1])
		}
	}
	to, _ := body["to"].([]any)
	if body["from"] != "PaySplit <no-reply@example.com>" || len(to) != 1 || to[0] != "ada@example.com" ||
		body["subject"] != email.Subject || body["text"] != email.Text || len(body) != 4 {
		t.Errorf("body = %v", body)
	}
}

func TestResendOmitsEmptyIdempotencyKey(t *testing.T) {
	t.Parallel()
	r := testResend(t, func(w http.ResponseWriter, req *http.Request) {
		if _, ok := req.Header["Idempotency-Key"]; ok {
			t.Error("sent an empty Idempotency-Key")
		}
	})
	e := email
	e.IdempotencyKey = ""
	if err := r.Send(t.Context(), e); err != nil {
		t.Fatal(err)
	}
}

func TestResendErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		status    int
		permanent bool
	}{
		{http.StatusBadRequest, true},
		{http.StatusUnauthorized, false}, // bad key: fix config, then retries succeed
		{http.StatusForbidden, false},
		{http.StatusNotFound, false},
		{http.StatusTooManyRequests, false},
		{http.StatusInternalServerError, false},
		{http.StatusBadGateway, false},
	}
	for _, tt := range tests {
		r := testResend(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tt.status)
			_, _ = io.WriteString(w, `{"message":"nope"}`+strings.Repeat("x", 2000))
		})
		err := r.Send(t.Context(), email)
		if err == nil {
			t.Fatalf("%d: Send() = nil", tt.status)
		}
		if got := errors.Is(err, contracts.ErrInvalidInput); got != tt.permanent {
			t.Errorf("%d: permanent = %v, want %v (%v)", tt.status, got, tt.permanent, err)
		}
		if strings.Contains(err.Error(), "re_test_key") || len(err.Error()) > maxErrorBodyBytes+100 {
			t.Errorf("%d: error leaks the key or is unbounded: %d bytes", tt.status, len(err.Error()))
		}
	}
}

func TestResendRejectsBadEmailWithoutCalling(t *testing.T) {
	t.Parallel()
	r := testResend(t, func(http.ResponseWriter, *http.Request) { t.Error("called Resend for an invalid email") })
	for name, e := range map[string]contracts.Email{
		"no recipient":         {Subject: "s"},
		"idempotency too long": {To: "a@example.com", IdempotencyKey: strings.Repeat("k", maxIdempotencyKey+1)},
	} {
		if err := r.Send(t.Context(), e); !errors.Is(err, contracts.ErrInvalidInput) {
			t.Errorf("%s: err = %v, want ErrInvalidInput", name, err)
		}
	}
}

func TestResendHonoursContext(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	r := testResend(t, func(http.ResponseWriter, *http.Request) { <-release })
	defer close(release)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := r.Send(ctx, email)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("Send() = %v, want a retryable deadline error", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("Send ignored the context deadline")
	}
}

func TestResendClientHasTimeout(t *testing.T) {
	t.Parallel()
	if c := NewResend("k", "f").client; c.Timeout <= 0 {
		t.Error("the HTTP client has no timeout")
	}
}
