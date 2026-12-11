package httpx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestChainOrder(t *testing.T) {
	t.Parallel()
	var order []string
	mw := func(name string) Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				order = append(order, name+" in")
				next.ServeHTTP(w, r)
				order = append(order, name+" out")
			})
		}
	}
	h := Chain(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { order = append(order, "handler") }), mw("a"), mw("b"))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))

	want := "a in, b in, handler, b out, a out"
	if got := strings.Join(order, ", "); got != want {
		t.Errorf("order = %s, want %s", got, want)
	}
}

func TestAccessLog(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		handler    http.HandlerFunc
		cancel     bool
		wantStatus float64
		wantBytes  float64
	}{
		{"explicit status", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("hello"))
		}, false, 201, 5},
		{"implicit 200 on write", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("hi")) }, false, 200, 2},
		{"nothing written", func(http.ResponseWriter, *http.Request) {}, false, 200, 0},
		{"client gone, nothing written", func(http.ResponseWriter, *http.Request) {}, true, 499, 0},
		{"first status wins", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			w.WriteHeader(http.StatusOK) // superfluous, ignored by net/http
		}, false, 404, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			logs := &logBuffer{}
			h := Chain(tt.handler, RequestID, AccessLog(slog.New(slog.NewJSONHandler(logs, nil))))
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/login?reset_token=SECRET", nil)
			req.RemoteAddr = "203.0.113.7:51234"
			req.Header.Set(RequestIDHeader, "rid-7")
			if tt.cancel {
				ctx, cancel := context.WithCancel(req.Context())
				cancel()
				req = req.WithContext(ctx)
			}
			h.ServeHTTP(httptest.NewRecorder(), req)

			lines := logs.lines(t)
			if len(lines) != 1 {
				t.Fatalf("logged %d lines, want 1", len(lines))
			}
			l := lines[0]
			checks := map[string]any{
				"msg": "http request", "method": "POST", "path": "/v1/login",
				"status": tt.wantStatus, "bytes": tt.wantBytes,
				"remote_ip": "203.0.113.7", "request_id": "rid-7",
			}
			for k, want := range checks {
				if l[k] != want {
					t.Errorf("%s = %v, want %v", k, l[k], want)
				}
			}
			if _, ok := l["duration_ms"].(float64); !ok {
				t.Errorf("duration_ms missing: %v", l)
			}
			if strings.Contains(logs.String(), "SECRET") {
				t.Error("query string was logged")
			}
		})
	}
}

func TestStatusRecorderUnwraps(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	s := &statusRecorder{ResponseWriter: rec}
	if err := http.NewResponseController(s).Flush(); err != nil {
		t.Errorf("Flush through statusRecorder = %v", err)
	}
	if !rec.Flushed {
		t.Error("flush did not reach the underlying writer")
	}
}

func TestRecover(t *testing.T) {
	t.Parallel()
	res, logs := newTestResponder()
	h := Chain(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("nil map write") }),
		RequestID, Recover(res))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/wallets", nil)
	req.Header.Set(RequestIDHeader, "rid-p")
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if rec.Header().Get("Connection") != "close" {
		t.Error("Connection: close not set")
	}
	env := decodeBody(t, rec)
	if env.Error == nil || env.Error.Code != "internal_error" || env.Error.RequestID != "rid-p" {
		t.Errorf("error = %+v", env.Error)
	}
	if strings.Contains(rec.Body.String(), "nil map") {
		t.Error("panic value leaked to the client")
	}
	lines := logs.lines(t)
	if len(lines) != 1 || lines[0]["panic"] != "nil map write" || lines[0]["request_id"] != "rid-p" ||
		!strings.Contains(fmt.Sprint(lines[0]["stack"]), "middleware_test.go") {
		t.Errorf("panic log = %v", lines)
	}
}

func TestRecoverAfterResponseStartedOnlyLogs(t *testing.T) {
	t.Parallel()
	res, logs := newTestResponder()
	h := Recover(res)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial"))
		panic("late")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))

	if rec.Code != http.StatusOK || rec.Body.String() != "partial" {
		t.Errorf("response changed after it started: %d %q", rec.Code, rec.Body.String())
	}
	if !strings.Contains(logs.String(), "late") {
		t.Error("panic not logged")
	}
}

func TestRecoverRepanicsAbortHandler(t *testing.T) {
	t.Parallel()
	res, logs := newTestResponder()
	h := Recover(res)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer func() {
		if v := recover(); v != http.ErrAbortHandler {
			t.Errorf("recovered %v, want http.ErrAbortHandler re-raised", v)
		}
		if logs.String() != "" {
			t.Errorf("abort was logged: %s", logs)
		}
	}()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
}

func TestTimeout(t *testing.T) {
	t.Parallel()
	res, _ := newTestResponder()
	var deadline time.Time
	h := Timeout(20 * time.Millisecond)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deadline, _ = r.Context().Deadline()
		// A well-behaved handler: blocks on something that honors ctx.
		<-r.Context().Done()
		res.Error(w, r, fmt.Errorf("query: %w", r.Context().Err()))
	}))
	start := time.Now()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))

	if deadline.IsZero() || deadline.Sub(start) > 20*time.Millisecond+50*time.Millisecond {
		t.Errorf("deadline = %v, want about 20ms after start", deadline.Sub(start))
	}
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if env := decodeBody(t, rec); env.Error.Code != "timeout" {
		t.Errorf("code = %q, want timeout", env.Error.Code)
	}
}

func TestTimeoutKeepsParentCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	var err error
	h := Timeout(time.Hour)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
		err = r.Context().Err()
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil).WithContext(ctx))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("ctx err = %v, want Canceled from the client", err)
	}
}

func TestSecurityHeaders(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))

	want := map[string]string{
		"Content-Security-Policy":   "default-src 'none'; frame-ancestors 'none'",
		"X-Content-Type-Options":    "nosniff",
		"X-Frame-Options":           "DENY",
		"Referrer-Policy":           "no-referrer",
		"Cache-Control":             "no-store",
		"Strict-Transport-Security": "max-age=31536000; includeSubDomains",
	}
	for k, v := range want {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
}
