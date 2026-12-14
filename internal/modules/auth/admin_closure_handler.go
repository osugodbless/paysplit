package auth

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

// handleAdminClosureStatus godoc
//
//	@Summary		Show a user's account closure
//	@ID				adminGetClosure
//	@Description	Whether the customer's account is closed, since when, and what it still holds: money_left, transfers_pending and salary_unsplit, as the user would see them. An admin can close it whatever it holds. Admin accounts and unknown ids are 404.
//	@Tags			admin
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"User id"	format(uuid)
//	@Success		200	{object}	httpx.Envelope[contracts.AdminClosureResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"user_not_found"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/users/{id}/closure [get]
func (h *AdminHandler) handleClosureStatus(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrUserNotFound)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	out, err := h.admin.AdminClosureStatus(r.Context(), p, id)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleCloseAccount godoc
//
//	@Summary		Close a user's account
//	@ID				adminCloseAccount
//	@Description	Closes the customer's account whatever it holds, as support does for an account that can't close itself. Money in the salary account, wallets and payouts stays where it is, frozen, until the account is reopened. Transfers already on their way still settle.
//	@Description	As when users close their own: every session ends, split rules pause, the salary account closes and is deactivated at the bank, every record is kept, and the user gets a security alert.
//	@Description	Needs a reason (1 to 500 characters, audited) and the admin's current_password, which counts toward the admin's sign-in lockout (429 too_many_password_attempts).
//	@Tags			admin
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path	string								true	"User id"	format(uuid)
//	@Param			body	body	contracts.AdminAccountActionRequest	true	"Reason and the admin's password"
//	@Success		204
//	@Failure		400	{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"user_not_found"
//	@Failure		409	{object}	httpx.ErrorEnvelope	"account_already_closed"
//	@Failure		415	{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		429	{object}	httpx.ErrorEnvelope	"too_many_password_attempts"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/users/{id}/close [post]
func (h *AdminHandler) handleCloseAccount(w http.ResponseWriter, r *http.Request) {
	h.accountAction(w, r, h.admin.AdminCloseAccount)
}

// handleReopenAccount godoc
//
//	@Summary		Reopen a user's account
//	@ID				adminReopenAccount
//	@Description	Reopens a closed customer account. The user can sign in again and the money the account holds is theirs to use: Run Now can split salary that arrived while it was closed. Split rules stay paused until the user resumes them.
//	@Description	The salary account comes back as it was if the bank hadn't deactivated it yet; otherwise it shows failed with next_step retry, and opening it again gives a new account number.
//	@Description	Needs a reason (1 to 500 characters, audited) and the admin's current_password, which counts toward the admin's sign-in lockout (429 too_many_password_attempts). The user gets a security alert.
//	@Tags			admin
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path	string								true	"User id"	format(uuid)
//	@Param			body	body	contracts.AdminAccountActionRequest	true	"Reason and the admin's password"
//	@Success		204
//	@Failure		400	{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"user_not_found"
//	@Failure		409	{object}	httpx.ErrorEnvelope	"account_not_closed"
//	@Failure		415	{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		429	{object}	httpx.ErrorEnvelope	"too_many_password_attempts"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/users/{id}/reopen [post]
func (h *AdminHandler) handleReopenAccount(w http.ResponseWriter, r *http.Request) {
	h.accountAction(w, r, h.admin.AdminReopenAccount)
}

func (h *AdminHandler) accountAction(w http.ResponseWriter, r *http.Request,
	act func(ctx context.Context, p contracts.Principal, userID uuid.UUID, in contracts.AdminAccountActionInput) error) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrUserNotFound)
		return
	}
	var req contracts.AdminAccountActionRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	if err := act(r.Context(), p, id, contracts.AdminAccountActionInput(req)); err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
