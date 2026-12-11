package httpx

import (
	"net/http"
	"strings"
)

// CORS lets browser apps on the allowed origins call the API. Origins are
// exact matches ("https://app.example.com"); there is no wildcard. With no
// origins it adds nothing, and browsers keep their same-origin rule.
//
// Authentication is a bearer token, not a cookie, so credentials are never
// allowed. An allowed preflight (OPTIONS with Access-Control-Request-Method)
// is answered with 204 here and never reaches the handlers; any other
// preflight goes on to the router, which answers 405.
func CORS(allowedOrigins []string) Middleware {
	allowed := make(map[string]bool, len(allowedOrigins))
	for _, o := range allowedOrigins {
		allowed[o] = true
	}
	return func(next http.Handler) http.Handler {
		if len(allowed) == 0 {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			// Caches must not reuse a response for a different origin.
			h.Add("Vary", "Origin")
			origin := r.Header.Get("Origin")
			if !allowed[origin] {
				next.ServeHTTP(w, r)
				return
			}

			h.Set("Access-Control-Allow-Origin", origin)
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				h.Add("Vary", "Access-Control-Request-Method")
				h.Add("Vary", "Access-Control-Request-Headers")
				h.Set("Access-Control-Allow-Methods", strings.Join(corsMethods, ", "))
				h.Set("Access-Control-Allow-Headers", strings.Join(corsRequestHeaders, ", "))
				h.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			h.Set("Access-Control-Expose-Headers", strings.Join(corsExposedHeaders, ", "))
			next.ServeHTTP(w, r)
		})
	}
}

var (
	corsMethods        = []string{"GET", "POST", "PUT", "PATCH", "DELETE"}
	corsRequestHeaders = []string{"Authorization", "Content-Type", "Idempotency-Key", RequestIDHeader}
	corsExposedHeaders = []string{RequestIDHeader, "Location", "Retry-After"}
)
