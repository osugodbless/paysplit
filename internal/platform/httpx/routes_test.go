package httpx

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPrefixedMux(t *testing.T) {
	t.Parallel()
	tests := []struct {
		pattern string
		ok      bool
	}{
		{"POST /v1/users", true},
		{"GET /v1/wallets/{id}", true},
		{"/v1/files/", true},
		{"GET   /v1/spaced", true},
		{"GET api.example.com/v1/x", true},
		{"GET /healthz", false},
		{"GET /", false},
		{"GET /v1", false},        // the bare prefix without a resource
		{"GET /v10/users", false}, // not /v1/
		{"GET /api/v1/users", false},
		{"GET api.example.com/users", false},
	}
	for _, tt := range tests {
		t.Run(tt.pattern, func(t *testing.T) {
			t.Parallel()
			p := NewPrefixedMux(http.NewServeMux(), APIPrefix)
			p.HandleFunc(tt.pattern, func(http.ResponseWriter, *http.Request) {})
			if err := p.Err(); (err == nil) != tt.ok {
				t.Errorf("Err() = %v, want ok=%v", err, tt.ok)
			}
		})
	}
}

func TestPrefixedMuxRegistersAndListsAllBadRoutes(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	p := NewPrefixedMux(mux, APIPrefix)
	p.Handle("GET /v1/ok", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	p.HandleFunc("GET /healthz", func(http.ResponseWriter, *http.Request) {})
	p.Handle("GET /readyz", http.NotFoundHandler())

	err := p.Err()
	if err == nil || !strings.Contains(err.Error(), "GET /healthz") || !strings.Contains(err.Error(), "GET /readyz") {
		t.Errorf("Err() = %v, want both unversioned routes named", err)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/ok", nil))
	if rec.Code != http.StatusTeapot {
		t.Errorf("route not registered on the mux: %d", rec.Code)
	}
}

// *http.ServeMux must keep satisfying Routes, so modules can be tested
// against a plain mux.
var _ Routes = (*http.ServeMux)(nil)
