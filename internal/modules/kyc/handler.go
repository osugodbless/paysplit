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
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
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

// handleIdentity godoc
//
//	@Summary		Verify a BVN or NIN
//	@ID				submitKYCIdentity
//	@Description	Checks the BVN or NIN against the first and last name on the caller's profile with the identity provider for their country (Nigeria only for now; set the country on the profile first). A match passes the identity check: the user is approved, or moved on to liveness where it is required. No match, or an unknown number, sets action_required with a reason to show; the user can correct their name or the number and try again. The answer is the new verification status either way. Five answered checks per 24 hours. Only the last four digits are kept; a keyed hash stops one BVN or NIN being verified on two accounts.
//	@Tags			kyc
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		contracts.KYCIdentityRequest	true	"The BVN or NIN"
//	@Success		200		{object}	httpx.Envelope[contracts.KYCStatusResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		409		{object}	httpx.ErrorEnvelope	"identity_in_use or kyc_transition_not_allowed (already verified)"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		422		{object}	httpx.ErrorEnvelope	"profile_incomplete, unsupported_country, verification_unavailable or kyc_attempts_exceeded"
//	@Failure		429		{object}	httpx.ErrorEnvelope	"too_many_requests"
//	@Header			429		{integer}	Retry-After			"Seconds to wait before trying again"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/kyc/identity [post]
func (h *Handler) handleIdentity(w http.ResponseWriter, r *http.Request) {
	var req contracts.KYCIdentityRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	st, err := h.service.SubmitIdentity(r.Context(), p, req)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, st)
}
