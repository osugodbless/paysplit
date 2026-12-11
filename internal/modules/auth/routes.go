package auth

import "github.com/osugodbless/paysplit/internal/platform/httpx"

func (h *Handler) RegisterAuthRoutes(mux httpx.Routes) {
	mux.HandleFunc("POST /v1/users", h.handleSignUp)
	mux.HandleFunc("POST /v1/login", h.handleLogin)
}
