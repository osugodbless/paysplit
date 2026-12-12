package auth

import "github.com/osugodbless/paysplit/internal/platform/httpx"

func (h *Handler) RegisterAuthRoutes(mux httpx.Routes) {
	mux.HandleFunc("POST /v1/auth/signup", h.handleSignUp)
	mux.HandleFunc("POST /v1/auth/verify-email", h.handleVerifyEmail)
	mux.HandleFunc("POST /v1/auth/resend-verification", h.handleResendVerification)
	mux.HandleFunc("POST /v1/auth/login", h.handleLogin)
	mux.HandleFunc("POST /v1/auth/refresh", h.handleRefresh)
}
