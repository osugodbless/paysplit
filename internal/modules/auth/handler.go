package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

type Handler struct {
	service contracts.AuthService
	*httpx.Responder
}

func NewHandler(service contracts.AuthService, responder *httpx.Responder) *Handler {
	return &Handler{
		service:   service,
		Responder: responder,
	}
}

func (h *Handler) handleSignUp(w http.ResponseWriter, r *http.Request) {
	var u contracts.SignupRequest

	err := h.ReadJSON(w, r, &u)
	if err != nil {
		h.BadRequestResponse(w, r, err)
		return
	}

	user, err := h.service.SignUp(r.Context(), u.Email, u.Password)
	if err != nil {
		var validationErr *validator.Validator
		switch {
		case errors.As(err, &validationErr):
			h.FailedValidationResponse(w, r, validationErr.Errors)
		case errors.Is(err, contracts.ErrUserAlreadyExists):
			h.RequestConflictResponse(w, r, contracts.ErrUserAlreadyExists)
		case errors.Is(err, context.Canceled):
			return
		case errors.Is(err, context.DeadlineExceeded):
			h.GatewayTimeoutResponse(w, r, err)
		default:
			h.ServerErrorResponse(w, r, err)
		}
		return
	}

	headers := make(http.Header)
	headers.Set("Location", fmt.Sprintf("/v1/users/%s", user.ID.String()))

	err = h.WriteJSON(w, http.StatusCreated, toUserResponse(user), headers)
	if err != nil {
		h.ServerErrorResponse(w, r, err)
	}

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

	err := h.ReadJSON(w, r, &u)
	if err != nil {
		h.BadRequestResponse(w, r, err)
		return
	}

	user, err := h.service.Login(r.Context(), u.Email, u.Password)
	if err != nil {
		var validationErr *validator.Validator
		switch {
		case errors.As(err, &validationErr):
			h.FailedValidationResponse(w, r, validationErr.Errors)
		case errors.Is(err, contracts.ErrInvalidCredentials) || errors.Is(err, contracts.ErrUserNotFound):
			h.UnauthorizedResponse(w, r, contracts.ErrInvalidCredentials)
		case errors.Is(err, context.Canceled):
			return
		case errors.Is(err, context.DeadlineExceeded):
			h.GatewayTimeoutResponse(w, r, err)
		default:
			h.ServerErrorResponse(w, r, err)
		}
		return
	}

	err = h.WriteJSON(w, http.StatusOK, toUserResponse(user), nil)
	if err != nil {
		h.ServerErrorResponse(w, r, err)
	}
}
