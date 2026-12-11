package httpx

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

const appOrigin = "https://app.paysplit.test"

func corsServe(t *testing.T, origins []string, method, origin, requestMethod string) (*httptest.ResponseRecorder, bool) {
	t.Helper()
	reached := false
	h := CORS(origins)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequestWithContext(t.Context(), method, "/v1/users", nil)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if requestMethod != "" {
		req.Header.Set("Access-Control-Request-Method", requestMethod)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec, reached
}

func TestCORSDisabledAddsNothing(t *testing.T) {
	t.Parallel()
	rec, reached := corsServe(t, nil, http.MethodGet, appOrigin, "")
	if !reached || len(rec.Header()) != 0 {
		t.Errorf("reached=%v headers=%v, want handler reached and no headers", reached, rec.Header())
	}
}

func TestCORSAllowedOrigin(t *testing.T) {
	t.Parallel()
	rec, reached := corsServe(t, []string{appOrigin}, http.MethodPost, appOrigin, "")
	if !reached {
		t.Fatal("handler not reached")
	}
	h := rec.Header()
	if h.Get("Access-Control-Allow-Origin") != appOrigin {
		t.Errorf("Allow-Origin = %q", h.Get("Access-Control-Allow-Origin"))
	}
	if h.Get("Access-Control-Expose-Headers") != "X-Request-ID, Location, Retry-After" {
		t.Errorf("Expose-Headers = %q", h.Get("Access-Control-Expose-Headers"))
	}
	if h.Get("Access-Control-Allow-Credentials") != "" {
		t.Error("credentials must never be allowed")
	}
	if !slices.Contains(h.Values("Vary"), "Origin") {
		t.Errorf("Vary = %v, want Origin", h.Values("Vary"))
	}
}

func TestCORSOtherOrigins(t *testing.T) {
	t.Parallel()
	for _, origin := range []string{"https://evil.test", "https://app.paysplit.test.evil.test", "http://app.paysplit.test", "null", ""} {
		rec, reached := corsServe(t, []string{appOrigin}, http.MethodGet, origin, "")
		if !reached {
			t.Errorf("%q: handler not reached", origin)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("%q: Allow-Origin = %q, want none", origin, got)
		}
		if !slices.Contains(rec.Header().Values("Vary"), "Origin") {
			t.Errorf("%q: Vary Origin missing; a cache could serve this to the allowed origin", origin)
		}
	}
}

func TestCORSPreflight(t *testing.T) {
	t.Parallel()
	rec, reached := corsServe(t, []string{appOrigin}, http.MethodOptions, appOrigin, http.MethodPost)
	if reached {
		t.Error("an allowed preflight reached the handler")
	}
	if rec.Code != http.StatusNoContent {
		t.Errorf("status = %d, want 204", rec.Code)
	}
	h := rec.Header()
	want := map[string]string{
		"Access-Control-Allow-Origin":  appOrigin,
		"Access-Control-Allow-Methods": "GET, POST, PUT, PATCH, DELETE",
		"Access-Control-Allow-Headers": "Authorization, Content-Type, Idempotency-Key, X-Request-ID",
		"Access-Control-Max-Age":       "600",
	}
	for k, v := range want {
		if got := h.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	for _, v := range []string{"Origin", "Access-Control-Request-Method", "Access-Control-Request-Headers"} {
		if !slices.Contains(h.Values("Vary"), v) {
			t.Errorf("Vary %v missing %s", h.Values("Vary"), v)
		}
	}
}

func TestCORSPreflightFromOtherOriginPassesThrough(t *testing.T) {
	t.Parallel()
	rec, reached := corsServe(t, []string{appOrigin}, http.MethodOptions, "https://evil.test", http.MethodPost)
	if !reached {
		t.Error("preflight from an unknown origin should reach the router (405)")
	}
	if rec.Header().Get("Access-Control-Allow-Methods") != "" {
		t.Error("unknown origin got preflight headers")
	}
}

// OPTIONS without Access-Control-Request-Method is not a preflight.
func TestCORSPlainOptionsIsNotPreflight(t *testing.T) {
	t.Parallel()
	rec, reached := corsServe(t, []string{appOrigin}, http.MethodOptions, appOrigin, "")
	if !reached || rec.Header().Get("Access-Control-Allow-Methods") != "" {
		t.Errorf("reached=%v; plain OPTIONS treated as preflight", reached)
	}
}
