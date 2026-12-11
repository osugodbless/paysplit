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
