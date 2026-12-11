package auth

import (
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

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
//	@Description	Creates a user with a lowercased email and a bcrypt-hashed password.
//	@Tags			auth
//	@Accept			json
//	@Produce		json
//	@Param			body	body		contracts.SignupRequest	true	"New account"
//	@Success		201		{object}	httpx.Envelope[contracts.UserResponse]
//	@Header			201		{string}	Location			"/v1/users/{id}"
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		409		{object}	httpx.ErrorEnvelope	"email_already_in_use"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Router			/v1/users [post]
func (h *Handler) handleSignUp(w http.ResponseWriter, r *http.Request) {
	var u contracts.SignupRequest
	if err := httpx.DecodeJSON(w, r, &u); err != nil {
		h.res.Error(w, r, err)
		return
	}

	user, err := h.service.SignUp(r.Context(), u.Email, u.Password)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}

	w.Header().Set("Location", "/v1/users/"+user.ID.String())
	h.res.Data(w, r, http.StatusCreated, toUserResponse(user))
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
