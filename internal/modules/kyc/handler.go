package kyc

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

// handleStatus godoc
//
//	@Summary		Get verification status
//	@ID				getKYCStatus
//	@Description	The caller's identity verification status, which checks have passed, the next step to take and what they may do. Statuses: not_started, in_progress, pending_review, action_required, approved, rejected, reverification_required. next_step is null once approved. Only approved users may run splits, receive salary or send transfers; eligibility carries the per-transaction and daily limits in kobo (100000000 is ₦1,000,000.00). The BVN or NIN shows only its last four digits.
//	@Tags			kyc
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.KYCStatusResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/kyc/status [get]
func (h *Handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	p, _ := httpx.PrincipalFrom(r.Context())
	st, err := h.service.Status(r.Context(), p.UserID)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, st)
}
