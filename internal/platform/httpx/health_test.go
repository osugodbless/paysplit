package httpx

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHealthz(t *testing.T) {
	t.Parallel()
	res, _ := newTestResponder()
	rec := httptest.NewRecorder()
	Healthz(res, "1.2.3").ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/healthz", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := string(decodeBody(t, rec).Data); got != `{"status":"ok","version":"1.2.3"}` {
		t.Errorf("data = %s", got)
	}
}

const readyTimeout = 50 * time.Millisecond

func TestReadyz(t *testing.T) {
	t.Parallel()
	ok := func(context.Context) error { return nil }
	down := func(context.Context) error { return errors.New("dial tcp 10.0.0.5:5432: connection refused") }
	hang := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }

	tests := []struct {
		name       string
		checks     map[string]func(context.Context) error
		wantStatus int
	}{
		{"no checks", nil, 200},
		{"all pass", map[string]func(context.Context) error{"database": ok, "cache": ok}, 200},
		{"one fails", map[string]func(context.Context) error{"database": down, "cache": ok}, 503},
		{"one hangs", map[string]func(context.Context) error{"database": hang}, 503},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res, logs := newTestResponder()
			rec := httptest.NewRecorder()
			start := time.Now()
			Readyz(res, readyTimeout, tt.checks).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", nil))

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			env := decodeBody(t, rec)
			if tt.wantStatus == 200 {
				if string(env.Data) != `{"status":"ready"}` {
					t.Errorf("data = %s", env.Data)
				}
				return
			}
			if env.Error.Code != "not_ready" {
				t.Errorf("code = %q", env.Error.Code)
			}
			if strings.Contains(rec.Body.String(), "10.0.0.5") || strings.Contains(rec.Body.String(), "database") {
				t.Errorf("failure detail sent to the client: %s", rec.Body)
			}
			if !strings.Contains(logs.String(), `"check":"database"`) {
				t.Errorf("failing check not logged: %s", logs)
			}
			if took := time.Since(start); took > readyTimeout+time.Second {
				t.Errorf("took %v; checks must stop at the timeout", took)
			}
		})
	}
}
