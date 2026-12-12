package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/platform/config"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

// stubModule registers a route that works and one that panics.
type stubModule struct{ res *httpx.Responder }

func (m stubModule) RegisterRoutes(mux httpx.Routes) {
	mux.HandleFunc("GET /v1/ok", func(w http.ResponseWriter, r *http.Request) {
		m.res.Data(w, r, http.StatusOK, "fine")
	})
	mux.HandleFunc("GET /v1/boom", func(http.ResponseWriter, *http.Request) { panic("boom") })
	mux.HandleFunc("GET /v1/client", func(w http.ResponseWriter, r *http.Request) {
		c, ok := httpx.ClientFrom(r.Context())
		if !ok {
			m.res.Error(w, r, errors.New("no client info in the request context"))
			return
		}
		m.res.Data(w, r, http.StatusOK, c.IP.String()+" "+c.UserAgent)
	})
	mux.HandleFunc("GET /v1/deadline", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Context().Deadline(); !ok {
			m.res.Error(w, r, errors.New("no deadline on the request context"))
			return
		}
		m.res.Data(w, r, http.StatusOK, "has deadline")
	})
}

func newTestHandler(t *testing.T, ready error) (http.Handler, *bytes.Buffer) {
	t.Helper()
	logs := &bytes.Buffer{}
	log := slog.New(slog.NewJSONHandler(logs, nil))
	res := httpx.NewResponder(log)
	cfg := config.ServerConfig{Version: "9.9.9", CORSAllowedOrigins: []string{"https://app.paysplit.test"}}
	checks := map[string]func(context.Context) error{"database": func(context.Context) error { return ready }}
	h, err := routes(cfg, log, res, checks, stubModule{res})
	if err != nil {
		t.Fatal(err)
	}
	return h, logs
}

func TestRoutesChain(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, method, path string
		ready              error
		wantStatus         int
		wantBody           string // substring
	}{
		{"liveness", "GET", "/v1/healthz", nil, 200, `{"data":{"status":"ok","version":"9.9.9"}}`},
		{"liveness ignores the database", "GET", "/v1/healthz", errors.New("down"), 200, `"ok"`},
		{"ready", "GET", "/v1/readyz", nil, 200, `{"data":{"status":"ready"}}`},
		{"not ready", "GET", "/v1/readyz", errors.New("down"), 503, `"code":"not_ready"`},
		{"module route", "GET", "/v1/ok", nil, 200, `{"data":"fine"}`},
		{"client info reaches handlers", "GET", "/v1/client", nil, 200, `{"data":"192.0.2.1 "}`},
		{"handlers run with a deadline", "GET", "/v1/deadline", nil, 200, `"has deadline"`},
		{"panic", "GET", "/v1/boom", nil, 500, `"code":"internal_error"`},
		{"unknown route", "GET", "/v1/nope", nil, 404, `"code":"not_found"`},
		{"wrong method", "POST", "/v1/healthz", nil, 405, `"code":"method_not_allowed"`},
		{"old health path is gone", "GET", "/v1/healthcheck", nil, 404, `"code":"not_found"`},
		{"unversioned healthz is gone", "GET", "/healthz", nil, 404, `"code":"not_found"`},
		{"unversioned readyz is gone", "GET", "/readyz", nil, 404, `"code":"not_found"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h, logs := newTestHandler(t, tt.ready)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), tt.method, tt.path, nil))

			if rec.Code != tt.wantStatus || !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Fatalf("got %d %s, want %d containing %s", rec.Code, rec.Body, tt.wantStatus, tt.wantBody)
			}
			id := rec.Header().Get(httpx.RequestIDHeader)
			if id == "" {
				t.Error("no X-Request-ID on the response")
			}
			if tt.wantStatus >= 400 && !strings.Contains(rec.Body.String(), `"request_id":"`+id+`"`) {
				t.Errorf("error body does not carry the request id %s: %s", id, rec.Body)
			}
			if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Error("security headers missing")
			}
			// The access log runs outside Recover, so it logs the final status.
			if !strings.Contains(logs.String(), `"msg":"http request"`) ||
				!strings.Contains(logs.String(), `"status":`+strconv.Itoa(tt.wantStatus)) {
				t.Errorf("access log missing or wrong status: %s", logs)
			}
		})
	}
}

func TestRoutesCORSPreflight(t *testing.T) {
	t.Parallel()
	h, _ := newTestHandler(t, nil)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodOptions, "/v1/ok", nil)
	req.Header.Set("Origin", "https://app.paysplit.test")
	req.Header.Set("Access-Control-Request-Method", "GET")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "https://app.paysplit.test" {
		t.Errorf("preflight: %d %v", rec.Code, rec.Header())
	}
}

// unversionedModule registers a route outside /v1/.
type unversionedModule struct{}

func (unversionedModule) RegisterRoutes(mux httpx.Routes) {
	mux.HandleFunc("GET /status", func(http.ResponseWriter, *http.Request) {})
}

func TestRoutesRefuseUnversionedRoutes(t *testing.T) {
	t.Parallel()
	res := httpx.NewResponder(slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)))
	_, err := routes(config.ServerConfig{}, slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)), res, nil, unversionedModule{})
	if err == nil || !strings.Contains(err.Error(), "GET /status") {
		t.Errorf("routes() error = %v, want it to name GET /status", err)
	}
}

// The real modules, as wired in production, must all be under /v1/.
func TestWiredModulesAreVersioned(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))
	res := httpx.NewResponder(log)
	if _, err := routes(config.ServerConfig{}, log, res, nil, wire(config.MailConfig{}, nil, nil, res, log, nil).modules...); err != nil {
		t.Error(err)
	}
}

// A typo in a rate limit pattern would silently limit nothing.
func TestRateLimitsNameRealRoutes(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))
	res := httpx.NewResponder(log)
	mux := http.NewServeMux()
	api := httpx.NewPrefixedMux(mux, httpx.APIPrefix)
	register(api, config.ServerConfig{}, res, nil, wire(config.MailConfig{}, nil, nil, res, log, nil).modules)
	for _, rt := range rateLimits() {
		method, path, _ := strings.Cut(rt.Pattern, " ")
		req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
		if _, pattern := mux.Handler(req); pattern != rt.Pattern {
			t.Errorf("rate limit %q matches route %q", rt.Pattern, pattern)
		}
	}
}

func TestLoginIsRateLimited(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))
	res := httpx.NewResponder(log)
	h, err := routes(config.ServerConfig{}, log, res, nil, wire(config.MailConfig{}, nil, nil, res, log, nil).modules...)
	if err != nil {
		t.Fatal(err)
	}
	send := func() *httptest.ResponseRecorder {
		// A malformed body fails before any database call.
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/auth/login", strings.NewReader("{"))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "192.0.2.7:4000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	for i := range 20 {
		if rec := send(); rec.Code != http.StatusBadRequest {
			t.Fatalf("request %d: %d %s", i+1, rec.Code, rec.Body)
		}
	}
	rec := send()
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" ||
		!strings.Contains(rec.Body.String(), `"too_many_requests"`) || rec.Header().Get("X-Request-Id") == "" {
		t.Errorf("21st login: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
}
