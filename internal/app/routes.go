package app

import (
	"encoding/json"
	"net/http"

	"github.com/osugodbless/paysplit/internal/platform/config"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Module interface {
	RegisterRoutes(mux *http.ServeMux)
}

func routes(mux *http.ServeMux, responder *httpx.Responder, modules ...Module) http.Handler {
	for _, module := range modules {
		module.RegisterRoutes(mux)
	}

	return httpx.RecoverPanic(responder)(httpx.LogRequest(responder)(httpx.SetSecurityHeaders(mux)))
}

func handleHealthCheck(mux *http.ServeMux, config config.ServerConfig) {
	mux.HandleFunc("GET /v1/healthcheck", func(w http.ResponseWriter, r *http.Request) {
		serverHealth := struct {
			Name       string            `json:"name"`
			Status     string            `json:"status"`
			SystemInfo map[string]string `json:"system_info"`
		}{
			Name:   "Paysplit API Server",
			Status: "available",
			SystemInfo: map[string]string{
				"environment": config.Env,
				"version":     config.Version,
			},
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(serverHealth); err != nil {
			http.Error(w, "The server encountered a problem and could not process your request", http.StatusInternalServerError)
		}

	})
}
