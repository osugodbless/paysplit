package auth

import (
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

// handleClosureStatus godoc
//
//	@Summary		Check whether the account can close
//	@ID				getClosureStatus
//	@Description	Lists what keeps the caller's account from closing, in a fixed order: money_left (money still held in the salary account, wallets or payouts in progress), transfers_pending (beneficiary transfers not yet settled) and salary_unsplit (salary payments no split has taken).
//	@Description	Wallets can't be withdrawn from, so an account that holds money is closed by support instead.
//	@Tags			profile
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.ClosureStatusResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/me/closure [get]
func (h *Handler) handleClosureStatus(w http.ResponseWriter, r *http.Request) {
	p, _ := httpx.PrincipalFrom(r.Context())
	out, err := h.service.ClosureStatus(r.Context(), p)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleCloseAccount godoc
//
//	@Summary		Close the account
//	@ID				closeAccount
//	@Description	Closes the caller's account once nothing is left in it (see GET /v1/me/closure); otherwise 422 account_not_empty and nothing changes.
//	@Description	Needs current_password. A wrong one counts toward the sign-in lockout: 5 in a row lock sign-in and sensitive changes for 15 minutes, answered with 429 too_many_password_attempts.
//	@Description	Closing ends every session, pauses the split rules and closes the salary account, which is then deactivated at the bank so it takes no more pay-ins. Every record is kept: transactions, splits, receipts and statements. A closed account can't sign in (403 account_closed) or reset its password, and its email stays taken. The owner gets a security alert.
//	@Tags			profile
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body	contracts.CloseAccountRequest	true	"The current password"
//	@Success		204
//	@Failure		400	{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		415	{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		422	{object}	httpx.ErrorEnvelope	"account_not_empty"
//	@Failure		429	{object}	httpx.ErrorEnvelope	"too_many_password_attempts"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/me/close [post]
func (h *Handler) handleCloseAccount(w http.ResponseWriter, r *http.Request) {
	var req contracts.CloseAccountRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	if err := h.service.CloseAccount(r.Context(), p, contracts.CloseAccountInput(req)); err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
