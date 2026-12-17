package auth

import (
	"context"
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

const (
	// signupAccepted is the answer to every valid signup, new email or not.
	signupAccepted = "Check your email to continue."
	emailVerified  = "Email verified."
	// resendAccepted is the answer to every valid resend, whatever the email's state.
	resendAccepted = "If this email needs verifying, a new code is on its way."
	// forgotAccepted is the answer to every valid forgot-password request.
	forgotAccepted   = "If this email has an account, a reset code is on its way."
	passwordWasReset = "Password reset. Log in with your new password."
)

// Handler serves the auth routes. Every response is in the httpx envelope;
// errors are mapped to status codes by httpx.Responder.Error.
type Handler struct {
	service  contracts.AuthService
	verifier contracts.SessionVerifier
	res      *httpx.Responder
}

func NewHandler(service contracts.AuthService, verifier contracts.SessionVerifier, res *httpx.Responder) *Handler {
	return &Handler{service: service, verifier: verifier, res: res}
}

// handleSignUp godoc
//
//	@Summary		Register an account
//	@ID				signUp
//	@Description	Every valid request gets the same 202, whether or not the email is registered, so the endpoint doesn't reveal which emails have accounts.
//	@Description	A new email creates the account and emails a 6-digit verification code that expires in 15 minutes. A registered one (any letter case) creates nothing and sends its owner a security alert, at most once a day.
//	@Description	Passwords: 8 characters to 72 bytes, not a common password, not the email or the part before @.
//	@Tags			auth
//	@Accept			json
//	@Produce		json
//	@Param			body	body		contracts.SignupRequest	true	"New account"
//	@Success		202		{object}	httpx.Envelope[contracts.SignupResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input with a message per field in fields, or malformed_body"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		429		{object}	httpx.ErrorEnvelope	"too_many_requests: too many requests from this client or for this email; wait Retry-After seconds"
//	@Header			429		{integer}	Retry-After			"Seconds until a request is allowed again"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/auth/signup [post]
func (h *Handler) handleSignUp(w http.ResponseWriter, r *http.Request) {
	var req contracts.SignupRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}

	if err := h.service.SignUp(r.Context(), contracts.SignUpInput(req)); err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusAccepted, contracts.SignupResponse{Message: signupAccepted})
}

// handleVerifyEmail godoc
//
//	@Summary		Verify an email address
//	@ID				verifyEmail
//	@Description	Checks the 6-digit code from the verification email. A code expires 15 minutes after it is sent, works once, and is burned after 5 wrong tries; resending replaces it.
//	@Description	An unknown email and a wrong, expired, used or burned code all get the same 400 invalid_verification_code. Success queues the welcome email.
//	@Tags			auth
//	@Accept			json
//	@Produce		json
//	@Param			body	body		contracts.VerifyEmailRequest	true	"Email and code"
//	@Success		200		{object}	httpx.Envelope[contracts.MessageResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_verification_code, invalid_input (see fields) or malformed_body"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		429		{object}	httpx.ErrorEnvelope	"too_many_requests: too many requests from this client or for this email; wait Retry-After seconds"
//	@Header			429		{integer}	Retry-After			"Seconds until a request is allowed again"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/auth/verify-email [post]
func (h *Handler) handleVerifyEmail(w http.ResponseWriter, r *http.Request) {
	var req contracts.VerifyEmailRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	if err := h.service.VerifyEmail(r.Context(), contracts.VerifyEmailInput(req)); err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, contracts.MessageResponse{Message: emailVerified})
}

// handleResendVerification godoc
//
//	@Summary		Resend the verification code
//	@ID				resendVerification
//	@Description	Every valid request gets the same 202, so the endpoint doesn't reveal which emails have accounts or are verified.
//	@Description	An unverified account gets a new code, which replaces the old one, at most once a minute and 10 times a day.
//	@Tags			auth
//	@Accept			json
//	@Produce		json
//	@Param			body	body		contracts.ResendVerificationRequest	true	"Email"
//	@Success		202		{object}	httpx.Envelope[contracts.MessageResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		429		{object}	httpx.ErrorEnvelope	"too_many_requests: too many requests from this client or for this email; wait Retry-After seconds"
//	@Header			429		{integer}	Retry-After			"Seconds until a request is allowed again"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/auth/resend-verification [post]
func (h *Handler) handleResendVerification(w http.ResponseWriter, r *http.Request) {
	var req contracts.ResendVerificationRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	if err := h.service.ResendVerification(r.Context(), req.Email); err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusAccepted, contracts.MessageResponse{Message: resendAccepted})
}

func toUserResponse(user *contracts.User) contracts.UserResponse {
	return contracts.UserResponse{
		ID: user.ID.String(), FirstName: user.FirstName, LastName: user.LastName,
		Email: user.Email, Role: user.Role, CreatedAt: user.CreatedAt,
	}
}

func toTokenResponse(p contracts.TokenPair) contracts.TokenResponse {
	return contracts.TokenResponse{
		AccessToken: p.AccessToken, RefreshToken: p.RefreshToken, TokenType: "Bearer",
		AccessExpiresAt: p.AccessExpiresAt, RefreshExpiresAt: p.RefreshExpiresAt,
	}
}

// handleLogin godoc
//
//	@Summary		Log in
//	@ID				logIn
//	@Description	Checks an email and password and starts a session. An unknown email and a wrong password get the same 401. A correct password on an unverified email gets 403 email_not_verified.
//	@Description	Five wrong passwords in a row pause sign-in for 15 minutes and email the owner; during the pause even the right password gets the same 401. A sign-in from a new device (user agent) also emails the owner.
//	@Description	Send the access token as "Authorization: Bearer <token>". It lasts 15 minutes; swap the refresh token for a new pair at /v1/auth/refresh. The login ends 30 days after it started.
//	@Tags			auth
//	@Accept			json
//	@Produce		json
//	@Param			body	body		contracts.LoginRequest	true	"Credentials"
//	@Success		200		{object}	httpx.Envelope[contracts.LoginResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"invalid_credentials"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"email_not_verified"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		429		{object}	httpx.ErrorEnvelope	"too_many_requests: too many requests from this client or for this email; wait Retry-After seconds"
//	@Header			429		{integer}	Retry-After			"Seconds until a request is allowed again"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/auth/login [post]
func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req contracts.LoginRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	got, err := h.service.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.res.Data(w, r, http.StatusOK, contracts.LoginResponse{
		TokenResponse: toTokenResponse(got.Tokens), User: toUserResponse(got.User),
	})
}

// handleRefresh godoc
//
//	@Summary		Refresh a session
//	@ID				refreshSession
//	@Description	Swaps a refresh token for a new access and refresh token. Each refresh token works once.
//	@Description	A client that lost the response may send the same refresh token again within 30 seconds and gets a new pair, as long as it has not used the pair it lost. Any other second use of a refresh token signs out its whole login and emails the owner a security alert.
//	@Tags			auth
//	@Accept			json
//	@Produce		json
//	@Param			body	body		contracts.RefreshRequest	true	"Refresh token"
//	@Success		200		{object}	httpx.Envelope[contracts.TokenResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"invalid_session: unknown, used, expired or revoked"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/auth/refresh [post]
func (h *Handler) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var req contracts.RefreshRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	pair, err := h.service.Refresh(r.Context(), req.RefreshToken)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.res.Data(w, r, http.StatusOK, toTokenResponse(pair))
}

// handleLogout godoc
//
//	@Summary		Log out
//	@ID				logOut
//	@Description	Ends the caller's login: the current session and every refresh of it. Other logins stay signed in.
//	@Tags			auth
//	@Produce		json
//	@Security		BearerAuth
//	@Success		204
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/auth/logout [post]
func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	h.endSessions(w, r, h.service.Logout)
}

// handleLogoutAll godoc
//
//	@Summary		Log out everywhere
//	@ID				logOutAll
//	@Description	Ends every session the caller's account has, on every device.
//	@Tags			auth
//	@Produce		json
//	@Security		BearerAuth
//	@Success		204
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/auth/logout-all [post]
func (h *Handler) handleLogoutAll(w http.ResponseWriter, r *http.Request) {
	h.endSessions(w, r, h.service.LogoutAll)
}

func (h *Handler) endSessions(w http.ResponseWriter, r *http.Request, end func(context.Context, contracts.Principal) error) {
	p, ok := httpx.PrincipalFrom(r.Context())
	if !ok {
		h.res.Error(w, r, contracts.ErrUnauthenticated)
		return
	}
	if err := end(r.Context(), p); err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleForgotPassword godoc
//
//	@Summary		Request a password reset code
//	@ID				forgotPassword
//	@Description	Every valid request gets the same 202, so the endpoint doesn't reveal which emails have accounts.
//	@Description	A registered email gets a 6-digit reset code that expires in 15 minutes, at most once a minute and 10 times a day. A new code replaces the old one.
//	@Tags			auth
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
//	@Router			/v1/auth/password/forgot [post]
func (h *Handler) handleForgotPassword(w http.ResponseWriter, r *http.Request) {
	var req contracts.ForgotPasswordRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	if err := h.service.ForgotPassword(r.Context(), req.Email); err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusAccepted, contracts.MessageResponse{Message: forgotAccepted})
}

// handleResetPassword godoc
//
//	@Summary		Reset the password with a code
//	@ID				resetPassword
//	@Description	Sets a new password using the code from the reset email. A code works once and is burned after 5 wrong tries.
//	@Description	An unknown email and a wrong, expired, used or burned code all get the same 400 invalid_reset_code.
//	@Description	Success signs out every device, clears a sign-in lockout, marks the email verified and emails the owner a security alert. Password rules are the signup rules.
//	@Tags			auth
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
//	@Router			/v1/auth/password/reset [post]
func (h *Handler) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var req contracts.ResetPasswordRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	if err := h.service.ResetPassword(r.Context(), contracts.ResetPasswordInput(req)); err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, contracts.MessageResponse{Message: passwordWasReset})
}

// handleChangePassword godoc
//
//	@Summary		Change the password
//	@ID				changePassword
//	@Description	Checks the current password and sets a new one. The caller stays signed in; every other login ends, and the owner gets a security alert.
//	@Description	A wrong current password is a 400 with a current_password field error. The new password follows the signup rules and must differ from the current one.
//	@Description	A wrong current password counts toward the sign-in lockout: 5 in a row lock sign-in and sensitive changes for 15 minutes, answered with 429 too_many_password_attempts.
//	@Tags			auth
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body	contracts.ChangePasswordRequest	true	"Current and new password"
//	@Success		204
//	@Failure		400	{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		415	{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		429	{object}	httpx.ErrorEnvelope	"too_many_password_attempts"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/auth/password/change [post]
func (h *Handler) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	p, ok := httpx.PrincipalFrom(r.Context())
	if !ok {
		h.res.Error(w, r, contracts.ErrUnauthenticated)
		return
	}
	var req contracts.ChangePasswordRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	if err := h.service.ChangePassword(r.Context(), p, contracts.ChangePasswordInput(req)); err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
