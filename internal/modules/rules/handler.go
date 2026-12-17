package rules

import (
	"context"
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

// handleCreate godoc
//
//	@Summary		Create a split rule
//	@ID				createRule
//	@Description	Saves a draft rule sending part of each salary to one of the caller's wallets or beneficiaries. A draft never executes; it runs only once activated.
//	@Description	method fixed takes amount in kobo (5000000 is ₦50,000.00); method percentage takes basis_points of the original salary (2500 is 25%), and the caller's percentage rules can't add up to more than 10000 (100%). Priority 1 runs first and 10 last; equal priorities run the older rule first.
//	@Description	A wallet or beneficiary has at most one rule: a second gets 409 rule_exists, so change the existing rule instead. GET /v1/rules/destination finds it. A user has at most 50 rules. Creating rules doesn't need identity verification; activating them will.
//	@Tags			rules
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		contracts.CreateRuleRequest	true	"The new rule"
//	@Success		201		{object}	httpx.Envelope[contracts.RuleResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404		{object}	httpx.ErrorEnvelope	"wallet_not_found or beneficiary_not_found: not the caller's, or deleted"
//	@Failure		409		{object}	httpx.ErrorEnvelope	"rule_exists"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		422		{object}	httpx.ErrorEnvelope	"rule_percentages_over_100 or too_many_rules"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/rules [post]
func (h *Handler) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req contracts.CreateRuleRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	rule, err := h.service.Create(r.Context(), p, req)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.Header().Set("Location", "/v1/rules/"+rule.ID.String())
	h.res.Data(w, r, http.StatusCreated, rule)
}

// handleList godoc
//
//	@Summary		List split rules
//	@ID				listRules
//	@Description	The caller's rules in execution order: priority 1 first, then the older rule first within a priority. Leave out status for all rules, or pass draft, active or paused for those only. Deleted rules are never listed. A destination's name is null once it is deleted.
//	@Tags			rules
//	@Produce		json
//	@Security		BearerAuth
//	@Param			status	query		string	false	"Only rules with this status"	Enums(draft, active, paused)
//	@Success		200		{object}	httpx.Envelope[contracts.RuleListResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields)"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/rules [get]
func (h *Handler) handleList(w http.ResponseWriter, r *http.Request) {
	p, _ := httpx.PrincipalFrom(r.Context())
	out, err := h.service.List(r.Context(), p, contracts.RuleStatus(r.URL.Query().Get("status")))
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleGet godoc
//
//	@Summary		Get a split rule
//	@ID				getRule
//	@Description	One of the caller's rules. Another user's rule is 404, as a missing one is.
//	@Tags			rules
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Rule id"	format(uuid)
//	@Success		200	{object}	httpx.Envelope[contracts.RuleResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"rule_not_found"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/rules/{id} [get]
func (h *Handler) handleGet(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrRuleNotFound)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	rule, err := h.service.Get(r.Context(), p, id)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, rule)
}

// handleDestination godoc
//
//	@Summary		Check a destination for a new rule
//	@ID				checkRuleDestination
//	@Description	For a rule form opened from a wallet or beneficiary: confirms the destination is the caller's and returns its name so the form starts with it chosen. can_create is false when it already has a rule, which is returned to change instead.
//	@Tags			rules
//	@Produce		json
//	@Security		BearerAuth
//	@Param			type	query		string	true	"Destination type"			Enums(wallet, beneficiary)
//	@Param			id		query		string	true	"Wallet or beneficiary id"	format(uuid)
//	@Success		200		{object}	httpx.Envelope[contracts.RuleDestinationCheck]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields)"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404		{object}	httpx.ErrorEnvelope	"wallet_not_found or beneficiary_not_found"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/rules/destination [get]
func (h *Handler) handleDestination(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id, err := uuid.Parse(q.Get("id"))
	if err != nil {
		h.res.Error(w, r, validator.NewValidatorError(map[string]string{"id": "id must be a wallet or beneficiary id"}))
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	out, err := h.service.CheckDestination(r.Context(), p, contracts.RuleDestinationType(q.Get("type")), id)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handlePriority godoc
//
//	@Summary		Change a split rule's priority
//	@ID				changeRulePriority
//	@Description	Moves one of the caller's rules to another priority: 1 runs first, 10 last. Within a priority the older rule still runs first, so a moved rule doesn't jump ahead of older rules there. Setting the priority it already has changes nothing. The rule list shows the new order.
//	@Tags			rules
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string								true	"Rule id"	format(uuid)
//	@Param			body	body		contracts.ChangeRulePriorityRequest	true	"The new priority"
//	@Success		200		{object}	httpx.Envelope[contracts.RuleResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404		{object}	httpx.ErrorEnvelope	"rule_not_found"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/rules/{id}/priority [patch]
func (h *Handler) handlePriority(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrRuleNotFound)
		return
	}
	var req contracts.ChangeRulePriorityRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	rule, err := h.service.ChangePriority(r.Context(), p, id, req.Priority)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, rule)
}

// handlePreview godoc
//
//	@Summary		Preview split rules on a salary
//	@ID				previewRules
//	@Description	Shows what the caller's active rules would do with a salary of amount kobo (50000000 is ₦500,000.00), with the same arithmetic as a real split. Set include_drafts to try draft rules too; paused rules are left out. Nothing is saved and no money moves.
//	@Description	Rules run in priority order. Percentages are of the whole salary however much earlier rules took, rounded down to the kobo. A rule gets all it asks for or nothing: one asking for more than is left is skipped_insufficient_funds, and later rules still get their turn. A percentage that rounds to 0 kobo is skipped_zero_amount. What is left stays in the salary account.
//	@Tags			rules
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		contracts.RulePreviewRequest	true	"The salary to try"
//	@Success		200		{object}	httpx.Envelope[contracts.RulePreviewResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/rules/preview [post]
func (h *Handler) handlePreview(w http.ResponseWriter, r *http.Request) {
	var req contracts.RulePreviewRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	out, err := h.service.Preview(r.Context(), p, req)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleActivate godoc
//
//	@Summary		Activate a split rule
//	@ID				activateRule
//	@Description	Lets a draft rule run on future salaries. Review it first with GET /v1/rules/{id}. The caller must have passed identity verification (403 kyc_required otherwise; see GET /v1/kyc/status) and the rule's wallet or beneficiary must still exist (422 rule_destination_deleted). Activating an active rule changes nothing; a paused rule is resumed instead (409 rule_status_conflict).
//	@Tags			rules
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Rule id"	format(uuid)
//	@Success		200	{object}	httpx.Envelope[contracts.RuleResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"kyc_required, or customer_required for an admin session"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"rule_not_found"
//	@Failure		409	{object}	httpx.ErrorEnvelope	"rule_status_conflict"
//	@Failure		422	{object}	httpx.ErrorEnvelope	"rule_destination_deleted"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/rules/{id}/activate [post]
func (h *Handler) handleActivate(w http.ResponseWriter, r *http.Request) {
	h.move(w, r, h.service.Activate)
}

// handlePause godoc
//
//	@Summary		Pause a split rule
//	@ID				pauseRule
//	@Description	Stops an active rule running on future salaries until it is resumed. Splits already done are kept. Pausing a paused rule changes nothing; a draft can't be paused (409 rule_status_conflict).
//	@Tags			rules
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Rule id"	format(uuid)
//	@Success		200	{object}	httpx.Envelope[contracts.RuleResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"rule_not_found"
//	@Failure		409	{object}	httpx.ErrorEnvelope	"rule_status_conflict"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/rules/{id}/pause [post]
func (h *Handler) handlePause(w http.ResponseWriter, r *http.Request) { h.move(w, r, h.service.Pause) }

// handleResume godoc
//
//	@Summary		Resume a split rule
//	@ID				resumeRule
//	@Description	Lets a paused rule run again, on the same checks as activation: the caller must be verified (403 kyc_required) and the destination must still exist (422 rule_destination_deleted). Resuming an active rule changes nothing; a draft is activated instead (409 rule_status_conflict).
//	@Tags			rules
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Rule id"	format(uuid)
//	@Success		200	{object}	httpx.Envelope[contracts.RuleResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"kyc_required, or customer_required for an admin session"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"rule_not_found"
//	@Failure		409	{object}	httpx.ErrorEnvelope	"rule_status_conflict"
//	@Failure		422	{object}	httpx.ErrorEnvelope	"rule_destination_deleted"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/rules/{id}/resume [post]
func (h *Handler) handleResume(w http.ResponseWriter, r *http.Request) {
	h.move(w, r, h.service.Resume)
}

func (h *Handler) move(w http.ResponseWriter, r *http.Request,
	fn func(context.Context, contracts.Principal, uuid.UUID) (contracts.RuleResponse, error)) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrRuleNotFound)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	rule, err := fn(r.Context(), p, id)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, rule)
}

// handleDelete godoc
//
//	@Summary		Delete a split rule
//	@ID				deleteRule
//	@Description	Removes one of the caller's rules, in any status. It stops running at once, leaves the rule list and GET returns 404 for it; its wallet or beneficiary can then take a new rule. Splits that already ran it keep their record of it.
//	@Tags			rules
//	@Security		BearerAuth
//	@Param			id	path	string	true	"Rule id"	format(uuid)
//	@Success		204	"Deleted"
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"rule_not_found, also for a rule already deleted"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/rules/{id} [delete]
func (h *Handler) handleDelete(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrRuleNotFound)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	if err := h.service.Delete(r.Context(), p, id); err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
