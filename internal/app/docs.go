package app

import (
	"encoding/json"
	"fmt"
	"net/http"

	httpSwagger "github.com/swaggo/http-swagger/v2"

	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

const (
	docsPath     = "/v1/docs/"
	docsSpecPath = docsPath + "openapi.json"
	// docsCSP lets the Swagger UI page load its own scripts and styles and
	// call the API on this host; everything else keeps the API's policy.
	docsCSP = "default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'"
)

// registerDocs serves the Swagger UI at /v1/docs/ and the spec at
// /v1/docs/openapi.json. The spec's host and schemes are dropped so "Try it
// out" calls whichever host serves the page, over the page's own scheme.
func registerDocs(mux httpx.Routes, spec []byte) error {
	var doc map[string]any
	if err := json.Unmarshal(spec, &doc); err != nil {
		return fmt.Errorf("docs: parse the spec: %w", err)
	}
	delete(doc, "host")
	delete(doc, "schemes")
	served, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("docs: encode the spec: %w", err)
	}
	mux.Handle("GET "+docsSpecPath, docsHeaders(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(served)
	})))
	ui := httpSwagger.Handler(httpSwagger.URL(docsSpecPath), httpSwagger.DocExpansion("none"))
	mux.Handle("GET "+docsPath, docsHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == docsPath {
			http.Redirect(w, r, docsPath+"index.html", http.StatusFound)
			return
		}
		ui.ServeHTTP(w, r)
	})))
	mux.Handle("GET /v1/docs", http.RedirectHandler(docsPath+"index.html", http.StatusFound))
	return nil
}

func docsHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", docsCSP)
		w.Header().Set("Cache-Control", "no-cache")
		next.ServeHTTP(w, r)
	})
}
