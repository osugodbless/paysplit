package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func testRouter(t *testing.T) http.Handler {
	t.Helper()
	res, _ := newTestResponder()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/users", func(w http.ResponseWriter, r *http.Request) {
		res.Data(w, r, http.StatusCreated, "created")
	})
	mux.HandleFunc("GET /v1/wallets/{id}", func(w http.ResponseWriter, r *http.Request) {
		res.Data(w, r, http.StatusOK, r.PathValue("id")+" "+r.Pattern)
	})
	mux.HandleFunc("DELETE /v1/wallets/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /v1/files/", func(w http.ResponseWriter, r *http.Request) {
		res.Data(w, r, http.StatusOK, "files")
	})
	return Router(mux, res)
}

func TestRouter(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, method, path string
		wantStatus         int
		wantCode           string // error code, "" for success
		wantAllow          string
		wantData           string
	}{
		{"match", "POST", "/v1/users", 201, "", "", `"created"`},
		{"path values and pattern", "GET", "/v1/wallets/w1", 200, "", "", `"w1 GET /v1/wallets/{id}"`},
		{"HEAD matches GET", "HEAD", "/v1/wallets/w1", 200, "", "", ""},
		{"unknown path", "GET", "/v1/nope", 404, "not_found", "", ""},
		{"root", "GET", "/", 404, "not_found", "", ""},
		{"wrong method", "GET", "/v1/users", 405, "method_not_allowed", "POST", ""},
		{"wrong method lists all", "PUT", "/v1/wallets/w1", 405, "method_not_allowed", "GET, HEAD, DELETE", ""},
		{"options without CORS", "OPTIONS", "/v1/users", 405, "method_not_allowed", "POST", ""},
		{"trailing slash redirect", "GET", "/v1/files", 307, "", "", ""},
	}
	h := testRouter(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), tt.method, tt.path, nil))

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tt.wantStatus, rec.Body.String())
			}
			if got := rec.Header().Get("Allow"); got != tt.wantAllow {
				t.Errorf("Allow = %q, want %q", got, tt.wantAllow)
			}
			if tt.wantCode != "" {
				env := decodeBody(t, rec)
				if env.Error == nil || env.Error.Code != tt.wantCode {
					t.Errorf("error = %+v, want code %s", env.Error, tt.wantCode)
				}
			}
			if tt.wantData != "" {
				if env := decodeBody(t, rec); string(env.Data) != tt.wantData {
					t.Errorf("data = %s, want %s", env.Data, tt.wantData)
				}
			}
		})
	}
}
