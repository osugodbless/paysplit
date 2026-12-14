package auth

import (
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

// AdminHandler serves admin sign-in and the admin's own account, apart
// from the customer routes.
type AdminHandler struct {
	admin    contracts.AdminAuthService
	auth     contracts.AuthService
	verifier contracts.SessionVerifier
	res      *httpx.Responder
}

func (h *AdminHandler) RegisterRoutes(mux httpx.Routes) {
	admin := func(f http.HandlerFunc) http.Handler {
		return httpx.RequireAuth(h.verifier, h.res)(httpx.RequireRole(contracts.RoleAdmin, contracts.ErrAdminRequired, h.res)(f))
	}
	mux.HandleFunc("POST /v1/admin/auth/login", h.handleLogin)
	mux.HandleFunc("POST /v1/admin/auth/refresh", h.handleRefresh)
	mux.Handle("POST /v1/admin/auth/logout", admin(h.handleLogout))
	mux.HandleFunc("POST /v1/admin/auth/password/forgot", h.handleForgotPassword)
	mux.HandleFunc("POST /v1/admin/auth/password/reset", h.handleResetPassword)
	mux.Handle("POST /v1/admin/auth/password/change", admin(h.handleChangePassword))
	mux.Handle("GET /v1/admin/me", admin(h.handleGetProfile))
	mux.Handle("PATCH /v1/admin/me", admin(h.handleUpdateProfile))
	mux.Handle("GET /v1/admin/users/{id}/closure", admin(h.handleClosureStatus))
	mux.Handle("POST /v1/admin/users/{id}/close", admin(h.handleCloseAccount))
	mux.Handle("POST /v1/admin/users/{id}/reopen", admin(h.handleReopenAccount))
}

func adminProfileResponse(u *contracts.User) contracts.AdminProfileResponse {
	return contracts.AdminProfileResponse{ID: u.ID.String(), Email: u.Email, FirstName: u.FirstName, LastName: u.LastName,
		Phone: maskPhone(u.Phone), Role: u.Role, CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt}
}

// handleLogin godoc
//
//	@Summary		Admin log in
//	@ID				adminLogIn
//	@Description	Signs in an admin account. Customer accounts can't sign in here, and admin accounts can't sign in at /v1/auth/login: either gets the same 401 as a wrong password, so neither login reveals the other's accounts.
//	@Description	Lockout, new-device alerts and token lifetimes are the customer login's. Refresh admin tokens at /v1/admin/auth/refresh. Every sign-in is in the audit log.
//	@Tags			admin
//	@Accept			json
//	@Produce		json
//	@Param			body	body		contracts.LoginRequest	true	"Credentials"
//	@Success		200		{object}	httpx.Envelope[contracts.LoginResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"invalid_credentials"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		429		{object}	httpx.ErrorEnvelope	"too_many_requests: too many requests from this client or for this email; wait Retry-After seconds"
//	@Header			429		{integer}	Retry-After			"Seconds until a request is allowed again"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/auth/login [post]
func (h *AdminHandler) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req contracts.LoginRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	got, err := h.admin.AdminLogin(r.Context(), req.Email, req.Password)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.res.Data(w, r, http.StatusOK, contracts.LoginResponse{TokenResponse: toTokenResponse(got.Tokens), User: toUserResponse(got.User)})
}

// handleRefresh godoc
//
//	@Summary		Refresh an admin session
//	@ID				adminRefreshSession
//	@Description	Swaps an admin refresh token for a new pair, with the customer refresh's rules. A customer's refresh token gets 401 invalid_session here.
//	@Tags			admin
//	@Accept			json
//	@Produce		json
//	@Param			body	body		contracts.RefreshRequest	true	"Refresh token"
//	@Success		200		{object}	httpx.Envelope[contracts.TokenResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"invalid_session: unknown, used, expired, revoked or not an admin's"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/auth/refresh [post]
func (h *AdminHandler) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var req contracts.RefreshRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	pair, err := h.admin.AdminRefresh(r.Context(), req.RefreshToken)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.res.Data(w, r, http.StatusOK, toTokenResponse(pair))
}

// handleLogout godoc
//
//	@Summary		Admin log out
//	@ID				adminLogOut
//	@Description	Ends the admin's current login: this session and every refresh of it. Audited.
//	@Tags			admin
//	@Security		BearerAuth
//	@Success		204
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/auth/logout [post]
func (h *AdminHandler) handleLogout(w http.ResponseWriter, r *http.Request) {
	p, _ := httpx.PrincipalFrom(r.Context())
	if err := h.auth.Logout(r.Context(), p); err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleForgotPassword godoc
//
//	@Summary		Request an admin password reset code
//	@ID				adminForgotPassword
//	@Description	Emails a 6-digit reset code to an admin account, with the customer flow's limits. Every valid request gets the same 202; customer emails get no code here.
//	@Tags			admin
//	@Accept			json
//	@Produce		json
//	@Param			body	body		contracts.ForgotPasswordRequest	true	"Email"
//	@Success		202		{object}	httpx.Envelope[contracts.MessageResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		429		{object}	httpx.ErrorEnvelope	"too_many_requests: too many requests from this client or for this email; wait Retry-After seconds"
//	@Header			429		{integer}	Retry-After			"Seconds until a request is allowed again"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/auth/password/forgot [post]
func (h *AdminHandler) handleForgotPassword(w http.ResponseWriter, r *http.Request) {
	var req contracts.ForgotPasswordRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	if err := h.admin.AdminForgotPassword(r.Context(), req.Email); err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusAccepted, contracts.MessageResponse{Message: forgotAccepted})
}

// handleResetPassword godoc
//
//	@Summary		Reset an admin password with a code
//	@ID				adminResetPassword
//	@Description	Sets a new admin password with the emailed code, signs out every device and is audited. A customer email gets the same 400 invalid_reset_code as a wrong code.
//	@Tags			admin
//	@Accept			json
//	@Produce		json
//	@Param			body	body		contracts.ResetPasswordRequest	true	"Email, code and new password"
//	@Success		200		{object}	httpx.Envelope[contracts.MessageResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_reset_code, invalid_input (see fields) or malformed_body"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		429		{object}	httpx.ErrorEnvelope	"too_many_requests: too many requests from this client or for this email; wait Retry-After seconds"
//	@Header			429		{integer}	Retry-After			"Seconds until a request is allowed again"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/auth/password/reset [post]
func (h *AdminHandler) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var req contracts.ResetPasswordRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	if err := h.admin.AdminResetPassword(r.Context(), contracts.ResetPasswordInput(req)); err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, contracts.MessageResponse{Message: passwordWasReset})
}

// handleChangePassword godoc
//
//	@Summary		Change the admin password
//	@ID				adminChangePassword
//	@Description	Checks the current password, sets the new one, ends the admin's other logins and emails a security alert. Audited.
//	@Description	A wrong current password counts toward the sign-in lockout: 5 in a row lock sign-in and sensitive changes for 15 minutes, answered with 429 too_many_password_attempts.
//	@Tags			admin
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body	contracts.ChangePasswordRequest	true	"Current and new password"
//	@Success		204
//	@Failure		400	{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		415	{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		429	{object}	httpx.ErrorEnvelope	"too_many_password_attempts"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/auth/password/change [post]
func (h *AdminHandler) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	p, _ := httpx.PrincipalFrom(r.Context())
	var req contracts.ChangePasswordRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	if err := h.auth.ChangePassword(r.Context(), p, contracts.ChangePasswordInput(req)); err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleGetProfile godoc
//
//	@Summary		Get the admin's profile
//	@ID				getAdminProfile
//	@Description	The signed-in admin's names, email and phone (masked).
//	@Tags			admin
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.AdminProfileResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/me [get]
func (h *AdminHandler) handleGetProfile(w http.ResponseWriter, r *http.Request) {
	p, _ := httpx.PrincipalFrom(r.Context())
	u, err := h.admin.AdminProfile(r.Context(), p)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, adminProfileResponse(u))
}

// handleUpdateProfile godoc
//
//	@Summary		Update the admin's profile
//	@ID				updateAdminProfile
//	@Description	Changes the first name, last name or phone; send at least one. Phones are Nigerian mobile numbers. Every change is in the audit log with the names of the fields changed, never their values.
//	@Description	Changing a phone already set needs current_password. A wrong password counts toward the sign-in lockout (5 in a row lock sign-in and sensitive changes for 15 minutes, answered with 429 too_many_password_attempts).
//	@Tags			admin
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		contracts.UpdateAdminProfileRequest	true	"Fields to change"
//	@Success		200		{object}	httpx.Envelope[contracts.AdminProfileResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		429		{object}	httpx.ErrorEnvelope	"too_many_password_attempts"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/me [patch]
func (h *AdminHandler) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	var req contracts.UpdateAdminProfileRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	u, err := h.admin.UpdateAdminProfile(r.Context(), p, contracts.UpdateAdminProfileInput(req))
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, adminProfileResponse(u))
}
