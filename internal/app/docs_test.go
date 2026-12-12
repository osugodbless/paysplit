package app

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/platform/config"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

func TestDocs(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.DiscardHandler)
	h, err := routes(config.ServerConfig{}, log, httpx.NewResponder(log), nil)
	if err != nil {
		t.Fatal(err)
	}
	get := func(method, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, path, nil))
		return rec
	}
	for _, path := range []string{"/v1/docs", "/v1/docs/"} {
		if rec := get(http.MethodGet, path); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/v1/docs/index.html" {
			t.Errorf("%s: %d %q", path, rec.Code, rec.Header().Get("Location"))
		}
	}

	rec := get(http.MethodGet, "/v1/docs/index.html")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `url: "\/v1\/docs\/openapi.json"`) ||
		rec.Header().Get("Content-Security-Policy") != docsCSP || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Errorf("index: %d %v", rec.Code, rec.Header())
	}
	if rec := get(http.MethodGet, "/v1/docs/swagger-ui-bundle.js"); rec.Code != http.StatusOK || rec.Body.Len() < 1000 {
		t.Errorf("ui script: %d, %d bytes", rec.Code, rec.Body.Len())
	}

	rec = get(http.MethodGet, "/v1/docs/openapi.json")
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("spec: %d %v", rec.Code, err)
	}
	paths, _ := doc["paths"].(map[string]any)
	_, hasHost := doc["host"]
	_, hasSchemes := doc["schemes"]
	if hasHost || hasSchemes || doc["swagger"] != "2.0" || paths["/v1/rules"] == nil {
		t.Errorf("spec: host %v, schemes %v, swagger %v, %d paths", hasHost, hasSchemes, doc["swagger"], len(paths))
	}

	if rec := get(http.MethodPost, "/v1/docs/index.html"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", rec.Code)
	}
	if rec := get(http.MethodGet, "/v1/healthz"); rec.Header().Get("Content-Security-Policy") == docsCSP {
		t.Error("the API lost its own policy")
	}
}
