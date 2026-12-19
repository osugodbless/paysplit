package auth

import (
	"net/http"

	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

func (h *Handler) RegisterAuthRoutes(mux httpx.Routes) {
	authed := httpx.RequireCustomer(h.verifier, h.res)
	mux.HandleFunc("POST /v1/auth/signup", h.handleSignUp)
	mux.HandleFunc("POST /v1/auth/verify-email", h.handleVerifyEmail)
	mux.HandleFunc("POST /v1/auth/resend-verification", h.handleResendVerification)
	mux.HandleFunc("POST /v1/auth/login", h.handleLogin)
	mux.HandleFunc("POST /v1/auth/refresh", h.handleRefresh)
	mux.Handle("POST /v1/auth/logout", authed(http.HandlerFunc(h.handleLogout)))
	mux.Handle("POST /v1/auth/logout-all", authed(http.HandlerFunc(h.handleLogoutAll)))
	mux.HandleFunc("POST /v1/auth/password/forgot", h.handleForgotPassword)
	mux.HandleFunc("POST /v1/auth/password/reset", h.handleResetPassword)
	mux.Handle("POST /v1/auth/password/change", authed(http.HandlerFunc(h.handleChangePassword)))
	mux.Handle("GET /v1/me", authed(http.HandlerFunc(h.handleGetProfile)))
	mux.Handle("PATCH /v1/me", authed(http.HandlerFunc(h.handleUpdateProfile)))
	mux.Handle("GET /v1/me/closure", authed(http.HandlerFunc(h.handleClosureStatus)))
	mux.Handle("POST /v1/me/close", authed(http.HandlerFunc(h.handleCloseAccount)))
}
