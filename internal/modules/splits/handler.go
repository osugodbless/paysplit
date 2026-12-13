package splits

import (
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Handler struct {
	service  *Service
	sessions contracts.SessionVerifier
	res      *httpx.Responder
}

// handlePreview godoc
//
//	@Summary		Review Run Now
//	@ID				previewRunNow
//	@Description	The caller's salary payments that no split has taken yet, oldest first (at most 12; more is true when others wait), each with what splitting it on its own would do now: the active rules in execution order with what each asks for and would get. Amounts are kobo (10000000 is ₦100,000.00).
//	@Description	A split of one payment spends at most the payment, and never more than the salary account holds (available). Percentages are of the payment. What a payment's rules don't take stays in the salary account and is never split again. Splitting all runs them in this order, each against what the ones before it left, so later payments may get less than shown when the salary account holds less than they add up to.
//	@Description	An empty list means nothing is waiting. Nothing changes.
//	@Tags			splits
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.RunNowPreviewResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"kyc_required"
//	@Failure		422	{object}	httpx.ErrorEnvelope	"no_active_rules"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/splits/run-now [get]
func (h *Handler) handlePreview(w http.ResponseWriter, r *http.Request) {
	p, _ := httpx.PrincipalFrom(r.Context())
	out, err := h.service.PreviewRunNow(r.Context(), p.UserID)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleRunNow godoc
//
//	@Summary		Run Now
//	@ID				runNow
//	@Description	Splits salary payments no split has taken yet by the caller's active rules, as reviewed with GET /v1/splits/run-now: one payment (income_id) or all of them (all: true), oldest first, at most 12 per call (more is true when others are left). Each payment gets its own run, recorded with trigger manual.
//	@Description	Wallets are paid at once. A beneficiary's share is held and its transfer sent in the background, so its item is pending until the transfer settles. A rule that asks for more than is left is skipped. Each run lists its items as successful, pending, failed or skipped, with counts. Amounts are kobo.
//	@Description	With all, the runs succeed or fail together. A payment is never split twice: one already split gets 409 income_already_split. Needs an Idempotency-Key: a retry with the same key and body returns the first answer and splits nothing again. Audited as split.executed.
//	@Tags			splits
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			Idempotency-Key	header		string					true	"Unique per Run Now, 1 to 255 visible ASCII characters"
//	@Param			body			body		contracts.RunNowRequest	true	"One payment, or all"
//	@Success		201				{object}	httpx.Envelope[contracts.RunNowResponse]
//	@Failure		400				{object}	httpx.ErrorEnvelope	"invalid_input (see fields), malformed_body or idempotency_key_required"
//	@Failure		401				{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403				{object}	httpx.ErrorEnvelope	"kyc_required"
//	@Failure		404				{object}	httpx.ErrorEnvelope	"salary_income_not_found"
//	@Failure		409				{object}	httpx.ErrorEnvelope	"income_already_split or idempotency_in_progress"
//	@Failure		415				{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		422				{object}	httpx.ErrorEnvelope	"no_active_rules, nothing_to_split or idempotency_key_reused"
//	@Failure		500				{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503				{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/splits/run-now [post]
func (h *Handler) handleRunNow(w http.ResponseWriter, r *http.Request) {
	var req contracts.RunNowRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	out, err := h.service.RunNow(r.Context(), p.UserID, req)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusCreated, out)
}
