package payins

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

type Handler struct {
	service  *Service
	verifier contracts.SessionVerifier
	res      *httpx.Responder
}

// handleEligibility godoc
//
//	@Summary		Review a user for a test pay-in
//	@ID				adminPayinEligibility
//	@Description	What an admin checks before a test salary pay-in: the user, their identity verification status, their salary account and the active split rules a confirmed pay-in would run, in execution order (destination, method, value, priority).
//	@Description	eligible is true only for a user who passed identity verification and has an active salary account; otherwise block says why (payin_kyc_required or payin_no_salary_account) and a pay-in for them is refused with the same code. Admin accounts are 404.
//	@Tags			admin
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"User id"	format(uuid)
//	@Success		200	{object}	httpx.Envelope[contracts.PayinEligibilityResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"user_not_found"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/users/{id}/payin-eligibility [get]
func (h *Handler) handleEligibility(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrUserNotFound)
		return
	}
	out, err := h.service.Eligibility(r.Context(), id)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleCreate godoc
//
//	@Summary		Start a test salary pay-in
//	@ID				createAdminPayin
//	@Description	Sends a test salary payment to an eligible user's salary account through Paystack, in test mode only: a test bank charge for the user's Paystack customer. No real money moves. Amount is kobo, from 10000 (₦100.00) to 1000000000 (₦10,000,000.00).
//	@Description	The pay-in comes back processing. It is confirmed only after Paystack's charge.success event reaches POST /v1/webhooks/paystack, the payment is verified with Paystack and the salary account records the income, exactly as for a real salary; follow it with GET /v1/admin/payins/{id}. A charge Paystack refuses or declines comes back failed with a reason.
//	@Description	Only for a user who passed identity verification and has an active salary account (422 payin_kyc_required or payin_no_salary_account). Needs an Idempotency-Key: a retry with the same key and body returns the first answer and starts no second payment. Audited as payin.initiated.
//	@Tags			admin
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			Idempotency-Key	header		string							true	"Unique per pay-in, 1 to 255 visible ASCII characters"
//	@Param			body			body		contracts.CreatePayinRequest	true	"The user and the amount"
//	@Success		201				{object}	httpx.Envelope[contracts.PayinResponse]
//	@Failure		400				{object}	httpx.ErrorEnvelope	"invalid_input (see fields), malformed_body or idempotency_key_required"
//	@Failure		401				{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403				{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		404				{object}	httpx.ErrorEnvelope	"user_not_found"
//	@Failure		409				{object}	httpx.ErrorEnvelope	"idempotency_in_progress"
//	@Failure		415				{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		422				{object}	httpx.ErrorEnvelope	"payin_kyc_required, payin_no_salary_account or idempotency_key_reused"
//	@Failure		429				{object}	httpx.ErrorEnvelope	"rate_limited: more than 10 pay-ins a minute from one address"
//	@Failure		500				{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503				{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/payins [post]
func (h *Handler) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req contracts.CreatePayinRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	out, err := h.service.Create(r.Context(), p, req)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.Header().Set("Location", "/v1/admin/payins/"+out.ID.String())
	h.res.Data(w, r, http.StatusCreated, out)
}

// handleList godoc
//
//	@Summary		List test salary pay-ins
//	@ID				listAdminPayins
//	@Description	The newest 50 pay-ins, from every admin, newest first; user_id narrows them to one user. Each is processing, confirmed (with its income) or failed (with a reason), as recorded; open one to check a processing pay-in with Paystack.
//	@Description	split summarizes the run the income started: its status (pending while a beneficiary transfer is unconfirmed), the salary it split, what went to wallets and beneficiaries, the remainder left in the salary account and how many rules succeeded, are pending, failed or were skipped. Open the pay-in for each rule.
//	@Tags			admin
//	@Produce		json
//	@Security		BearerAuth
//	@Param			user_id	query		string	false	"Only this user's pay-ins"	format(uuid)
//	@Success		200		{object}	httpx.Envelope[contracts.PayinListResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields)"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/payins [get]
func (h *Handler) handleList(w http.ResponseWriter, r *http.Request) {
	var userID *uuid.UUID
	if raw := r.URL.Query().Get("user_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			h.res.Error(w, r, validator.NewValidatorError(map[string]string{"user_id": "user_id must be a user id"}))
			return
		}
		userID = &id
	}
	out, err := h.service.List(r.Context(), userID)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleGet godoc
//
//	@Summary		Get a test salary pay-in
//	@ID				getAdminPayin
//	@Description	One pay-in and what came of it. status is confirmed only once the salary account has recorded the income, which is returned with its ledger journal. A pay-in still processing is checked with Paystack first, so a declined charge shows as failed.
//	@Description	split is the run the income started, null until it is split: its status (pending while a beneficiary transfer is unconfirmed, never successful before Paystack confirms it), the salary it split (base, kobo), what went to wallets and beneficiaries, and the remainder left in the salary account. split_items lists every rule as it ran: requested, available and actual kobo, and its status with the skip or failure reason.
//	@Tags			admin
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Pay-in id"	format(uuid)
//	@Success		200	{object}	httpx.Envelope[contracts.PayinDetailResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"payin_not_found"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/payins/{id} [get]
func (h *Handler) handleGet(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrPayinNotFound)
		return
	}
	out, err := h.service.Get(r.Context(), id)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}
