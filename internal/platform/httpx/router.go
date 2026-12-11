package httpx

import (
	"net/http"
	"strings"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// routedMethods are the methods tried when a request matches no route, to
// tell "no such path" (404) from "path exists, wrong method" (405).
var routedMethods = []string{
	http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
	http.MethodPatch, http.MethodDelete, http.MethodOptions,
}

var methodNotAllowedBody = ErrorBody{Code: "method_not_allowed", Message: "the method is not allowed for this resource"}

// Router serves mux, but answers requests that match no route in the error
// envelope instead of ServeMux's plain text: 404 not_found when no route has
// the path, 405 method_not_allowed (with an Allow header) when routes have
// the path but not the method. Modules register routes on mux with method
// patterns as usual ("POST /v1/users").
func Router(mux *http.ServeMux, res *Responder) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := mux.Handler(r); pattern != "" {
			// A match, or a redirect to one (trailing slash, unclean path).
			// mux.ServeHTTP sets r.Pattern and the path values.
			mux.ServeHTTP(w, r)
			return
		}
		if allow := allowedMethods(mux, r); len(allow) > 0 {
			w.Header().Set("Allow", strings.Join(allow, ", "))
			res.writeError(w, r, http.StatusMethodNotAllowed, methodNotAllowedBody)
			return
		}
		res.Error(w, r, contracts.ErrNotFound)
	})
}

// allowedMethods lists the methods that have a route for r's path.
func allowedMethods(mux *http.ServeMux, r *http.Request) []string {
	var allow []string
	probe := r.Clone(r.Context())
	for _, m := range routedMethods {
		if m == r.Method {
			continue
		}
		probe.Method = m
		if _, pattern := mux.Handler(probe); pattern != "" {
			allow = append(allow, m)
		}
	}
	return allow
}
