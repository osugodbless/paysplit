package app

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	apispec "github.com/osugodbless/paysplit/api"
	"github.com/osugodbless/paysplit/internal/platform/clock"
	"github.com/osugodbless/paysplit/internal/platform/config"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/internal/platform/ratelimit"
)

const (
	// requestTimeout is the deadline on every request's context. It is
	// shorter than the server's WriteTimeout, so a request that runs out of
	// time can still send its 503.
	requestTimeout = 8 * time.Second
	// readyTimeout bounds the readiness checks behind /v1/readyz.
	readyTimeout = 2 * time.Second
)

// Module is what every module exposes to the composition root.
type Module interface {
	RegisterRoutes(mux httpx.Routes)
}

// routes registers the health checks and every module's routes, and wraps
// them in the middleware chain. Every route must be under /v1/; routes
// returns an error naming any that is not, so the app refuses to start.
// Middleware order matters, outermost first:
//
//   - RequestID: every later log line and error body carries the id
//   - ClientInfo: the client IP and user agent, for audit records
//   - AccessLog: sees the final status, including a recovered panic's 500
//   - Recover: turns a panic anywhere below into a 500 envelope
//   - SecurityHeaders, CORS: on every response, including errors
//   - Timeout: the deadline the handlers run under
//   - rate limits: after ClientInfo, which gives the client IP
//   - Router: envelope 404 and 405 for requests that match no route
func routes(cfg config.ServerConfig, log *slog.Logger, res *httpx.Responder, ready map[string]func(context.Context) error, modules ...Module) (http.Handler, error) {
	mux := http.NewServeMux()
	api := httpx.NewPrefixedMux(mux, httpx.APIPrefix)
	register(api, cfg, res, ready, modules)
	if err := registerDocs(api, apispec.OpenAPI); err != nil {
		return nil, err
	}
	if err := api.Err(); err != nil {
		return nil, err
	}

	limit, err := ratelimit.Middleware(res, clock.System{}, rateLimits()...)
	if err != nil {
		return nil, err
	}
	return httpx.Chain(httpx.Router(mux, res),
		httpx.RequestID,
		httpx.ClientInfo(cfg.TrustedProxyHops),
		httpx.AccessLog(log),
		httpx.Recover(res),
		httpx.SecurityHeaders,
		httpx.CORS(cfg.CORSAllowedOrigins),
		httpx.Timeout(requestTimeout),
		limit,
	), nil
}

// register adds every route the API serves to api.
func register(api httpx.Routes, cfg config.ServerConfig, res *httpx.Responder, ready map[string]func(context.Context) error, modules []Module) {
	api.Handle("GET /v1/healthz", httpx.Healthz(res, cfg.Version))
	api.Handle("GET /v1/readyz", httpx.Readyz(res, readyTimeout, ready))
	for _, m := range modules {
		m.RegisterRoutes(api)
	}
}
