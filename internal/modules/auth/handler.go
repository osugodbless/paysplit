package auth

import (
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

// signupAccepted is the answer to every valid signup, new email or not.
const signupAccepted = "Check your email to continue."

// Handler serves the auth routes. Every response is in the httpx envelope;
// errors are mapped to status codes by httpx.Responder.Error.
type Handler struct {
	service contracts.AuthService
	res     *httpx.Responder
}

func NewHandler(service contracts.AuthService, res *httpx.Responder) *Handler {
	return &Handler{service: service, res: res}
}

// handleSignUp godoc
//
//	@Summary		Register an account
//	@ID				signUp
//	@Description	Every valid request gets the same 202, whether or not the email is registered, so the endpoint doesn't reveal which emails have accounts.
//	@Description	A new email creates the account and queues a welcome email. A registered one (any letter case) creates nothing and sends its owner a security alert, at most once a day.
//	@Description	Passwords: 8 characters to 72 bytes, not a common password, not the email or the part before @.
//	@Tags			auth
//	@Accept			json
//	@Produce		json
//	@Param			body	body		contracts.SignupRequest	true	"New account"
//	@Success		202		{object}	httpx.Envelope[contracts.SignupResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input with a message per field in fields, or malformed_body"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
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

func toUserResponse(user *contracts.User) *contracts.UserResponse {
	return &contracts.UserResponse{
		ID:        user.ID.String(),
		Email:     user.Email,
		CreatedAt: user.CreatedAt,
	}
}

// handleLogin godoc
//
//	@Summary		Log in
//	@ID				logIn
//	@Description	Checks an email and password. An unknown email and a wrong password get the same 401.
//	@Tags			auth
//	@Accept			json
//	@Produce		json
//	@Param			body	body		contracts.LoginRequest	true	"Credentials"
//	@Success		200		{object}	httpx.Envelope[contracts.UserResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"invalid_credentials"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/login [post]
func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	var u contracts.LoginRequest
	if err := httpx.DecodeJSON(w, r, &u); err != nil {
		h.res.Error(w, r, err)
		return
	}

	user, err := h.service.Login(r.Context(), u.Email, u.Password)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}

	h.res.Data(w, r, http.StatusOK, toUserResponse(user))
}
