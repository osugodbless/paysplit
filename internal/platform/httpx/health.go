package httpx

import (
	"context"
	"net/http"
	"time"
)

var notReadyBody = ErrorBody{Code: "not_ready", Message: "the service is not ready to take requests"}

// Healthz answers liveness probes: 200 as long as the process can serve
// HTTP. It checks no dependencies, so a database outage never gets the
// process restarted.
func Healthz(res *Responder, version string) http.Handler {
	type health struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res.Data(w, r, http.StatusOK, health{Status: "ok", Version: version})
	})
}

// Readyz answers readiness probes: 200 when every check passes within
// timeout (all checks share it), otherwise 503 not_ready. Which check failed
// and why is logged, never sent: the endpoint is public.
func Readyz(res *Responder, timeout time.Duration, checks map[string]func(context.Context) error) http.Handler {
	type ready struct {
		Status string `json:"status"`
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		for name, check := range checks {
			if err := check(ctx); err != nil {
				res.log.WarnContext(r.Context(), "readiness check failed",
					"check", name, "error", err.Error(), "request_id", RequestIDFrom(r.Context()))
				res.writeError(w, r, http.StatusServiceUnavailable, notReadyBody)
				return
			}
		}
		res.Data(w, r, http.StatusOK, ready{Status: "ready"})
	})
}
