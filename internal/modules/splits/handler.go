package splits

import (
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/internal/platform/validator"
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
//	@Failure		403	{object}	httpx.ErrorEnvelope	"kyc_required, or customer_required for an admin session"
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
//	@Failure		403				{object}	httpx.ErrorEnvelope	"kyc_required, or customer_required for an admin session"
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

// handleList godoc
//
//	@Summary		List split history
//	@ID				listSplits
//	@Description	The caller's splits, newest first: one per salary payment split, automatically when it arrived or by Run Now (trigger). Each shows when it ran, the salary (base), what it could spend (available), the totals to wallets and beneficiaries, what stayed in the salary account (remainder), its status and its items counted by status. Amounts are kobo (10000000 is ₦100,000.00); to_wallets + to_beneficiaries + remainder = base.
//	@Description	status is pending while a beneficiary transfer is still settling, successful when every rule was paid, partially_completed when some were and others were skipped or failed, failed when none were. Pass next_before as before for the next page.
//	@Tags			splits
//	@Produce		json
//	@Security		BearerAuth
//	@Param			before	query		string	false	"Split id from next_before"	format(uuid)
//	@Param			limit	query		int		false	"Page size, 1 to 100"		minimum(1)	maximum(100)	default(20)
//	@Success		200		{object}	httpx.Envelope[contracts.SplitRunListResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (before or limit)"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/splits [get]
func (h *Handler) handleList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	v := validator.NewValidator()
	var before *uuid.UUID
	if raw := q.Get("before"); raw != "" {
		b, err := uuid.Parse(raw)
		v.Check(err == nil, "before", "before must be a split id from next_before")
		before = &b
	}
	limit := defaultHistoryPage
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		v.Check(err == nil && n >= 1 && n <= maxHistoryPage, "limit", "limit must be a whole number from 1 to 100")
		limit = n
	}
	if !v.Valid() {
		h.res.Error(w, r, validator.NewValidatorError(v.Errors))
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	out, err := h.service.History(r.Context(), p.UserID, before, limit)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleGet godoc
//
//	@Summary		Get a split
//	@ID				getSplit
//	@Description	One of the caller's splits with every rule as it ran, in execution order: its name, destination, method, fixed amount or basis points, priority, what it asked for, what was left for it, what it got and its status. Skipped rules say why (insufficient_funds or zero_amount); failed payouts say why (failure_reason).
//	@Description	Each beneficiary item carries its payout's latest attempt (transfer): queued, sending, submitted or unknown while in flight, then successful, failed or reversed; attempt counts payouts sent again after never reaching Paystack. Wallet items and skipped rules have none. The record keeps the names and amounts it ran with, so later edits or deletes of rules, wallets and beneficiaries don't change it. Amounts are kobo.
//	@Tags			splits
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Split id"	format(uuid)
//	@Success		200	{object}	httpx.Envelope[contracts.SplitRunResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"split_run_not_found: not the caller's, or no such split"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/splits/{id} [get]
func (h *Handler) handleGet(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrSplitRunNotFound)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	out, err := h.service.Detail(r.Context(), p.UserID, id)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}
