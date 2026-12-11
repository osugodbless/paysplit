package httpx

import (
	"context"
	"net/http"
	"time"
)

var notReadyBody = ErrorBody{Code: "not_ready", Message: "the service is not ready to take requests"}

// Health is the liveness payload.
type Health struct {
	Status  string `json:"status" example:"ok"`
	Version string `json:"version" example:"1.0.0"`
}

// Ready is the readiness payload.
type Ready struct {
	Status string `json:"status" example:"ready"`
}

// Healthz answers liveness probes: 200 as long as the process can serve
// HTTP. It checks no dependencies, so a database outage never gets the
// process restarted.
//
//	@Summary		Liveness
//	@ID				liveness
//	@Description	200 whenever the process can serve HTTP. Never checks the database.
//	@Tags			health
//	@Produce		json
//	@Success		200	{object}	httpx.Envelope[httpx.Health]
//	@Router			/v1/healthz [get]
func Healthz(res *Responder, version string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res.Data(w, r, http.StatusOK, Health{Status: "ok", Version: version})
	})
}

// Readyz answers readiness probes: 200 when every check passes within
// timeout (all checks share it), otherwise 503 not_ready. Which check failed
// and why is logged, never sent: the endpoint is public.
//
//	@Summary		Readiness
//	@ID				readiness
//	@Description	200 when the database answers a ping within 2s. The failing check is logged, not returned.
//	@Tags			health
//	@Produce		json
//	@Success		200	{object}	httpx.Envelope[httpx.Ready]
//	@Failure		503	{object}	httpx.ErrorEnvelope	"code not_ready"
//	@Router			/v1/readyz [get]
func Readyz(res *Responder, timeout time.Duration, checks map[string]func(context.Context) error) http.Handler {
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
		res.Data(w, r, http.StatusOK, Ready{Status: "ready"})
	})
}
