package salary

import (
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Handler struct {
	service  *Service
	verifier contracts.SessionVerifier
	res      *httpx.Responder
}

// handleGet godoc
//
//	@Summary		Get the salary account
//	@ID				getSalaryAccount
//	@Description	The caller's dedicated salary account: status (not_started, pending, active or failed), the account number, name and bank to give their employer once active, and its balance in kobo (50000000 is ₦500,000.00). next_step says what to do when it isn't active; reason says why the last attempt failed. In test mode the bank is Paystack's Test Bank.
//	@Tags			salary
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.SalaryAccountResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/salary-account [get]
func (h *Handler) handleGet(w http.ResponseWriter, r *http.Request) {
	p, _ := httpx.PrincipalFrom(r.Context())
	a, err := h.service.Get(r.Context(), p.UserID)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, a)
}

// handleOpen godoc
//
//	@Summary		Open the salary account
//	@ID				openSalaryAccount
//	@Description	Opens the caller's dedicated salary account with the payment provider. PaySplit does this by itself as soon as identity verification is approved; call this to retry after a failure. Needs an approved user with a phone number on their profile. Safe to repeat: an active account, or an attempt under way, comes back as it is, and the provider never opens a second account for the same user. A provider failure is not an error here: the account comes back as failed, with a reason and next_step retry. No money moves.
//	@Tags			salary
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.SalaryAccountResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"kyc_required, or customer_required for an admin session"
//	@Failure		422	{object}	httpx.ErrorEnvelope	"profile_incomplete"
//	@Failure		429	{object}	httpx.ErrorEnvelope	"too_many_requests"
//	@Header			429	{integer}	Retry-After			"Seconds to wait before trying again"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/salary-account [post]
func (h *Handler) handleOpen(w http.ResponseWriter, r *http.Request) {
	p, _ := httpx.PrincipalFrom(r.Context())
	a, err := h.service.Open(r.Context(), p)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, a)
}
