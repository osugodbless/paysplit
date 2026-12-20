package beneficiary

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Handler struct {
	service  *Service
	verifier contracts.SessionVerifier
	res      *httpx.Responder
}

// handleBanks godoc
//
//	@Summary		List banks
//	@ID				listBanks
//	@Description	Nigerian banks that accept transfers, sorted by name. Use a bank's code as bank_code for a beneficiary.
//	@Tags			beneficiaries
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.BankListResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error (the payment provider failed)"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout, or provider_unavailable when Paystack is limiting or failing calls (try again later)"
//	@Router			/v1/banks [get]
func (h *Handler) handleBanks(w http.ResponseWriter, r *http.Request) {
	banks, err := h.service.Banks(r.Context())
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, contracts.BankListResponse{Banks: banks})
}

// handleCategories godoc
//
//	@Summary		List beneficiary categories
//	@ID				listBeneficiaryCategories
//	@Description	The categories a beneficiary can have, in display order.
//	@Tags			beneficiaries
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.BeneficiaryCategoriesResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Router			/v1/beneficiaries/categories [get]
func (h *Handler) handleCategories(w http.ResponseWriter, r *http.Request) {
	h.res.Data(w, r, http.StatusOK, contracts.BeneficiaryCategoriesResponse{Categories: contracts.BeneficiaryCategories})
}

// handleResolve godoc
//
//	@Summary		Look up an account name
//	@ID				resolveAccount
//	@Description	Asks the bank for the name on a 10-digit account number so the user can confirm it before saving a beneficiary. Saves nothing. The account number comes back masked.
//	@Tags			beneficiaries
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		contracts.ResolveAccountRequest	true	"Bank and account number"
//	@Success		200		{object}	httpx.Envelope[contracts.ResolveAccountResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (bank_code not supported, account_number not 10 digits) or malformed_body"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		422		{object}	httpx.ErrorEnvelope	"account_not_resolved"
//	@Failure		429		{object}	httpx.ErrorEnvelope	"too_many_requests"
//	@Header			429		{integer}	Retry-After			"Seconds to wait before trying again"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error (the payment provider failed)"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout, or provider_unavailable when Paystack is limiting or failing calls (try again later)"
//	@Router			/v1/beneficiaries/resolve [post]
func (h *Handler) handleResolve(w http.ResponseWriter, r *http.Request) {
	var req contracts.ResolveAccountRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	out, err := h.service.Resolve(r.Context(), req)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleCreate godoc
//
//	@Summary		Create a beneficiary
//	@ID				createBeneficiary
//	@Description	Confirms the account with the bank, registers it as a transfer recipient and saves it. The saved account_name is the bank's, not the client's. No money moves. One beneficiary per bank account; at most 100 per user.
//	@Tags			beneficiaries
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		contracts.CreateBeneficiaryRequest	true	"The new beneficiary"
//	@Success		201		{object}	httpx.Envelope[contracts.BeneficiaryResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		409		{object}	httpx.ErrorEnvelope	"beneficiary_exists"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		422		{object}	httpx.ErrorEnvelope	"account_not_resolved, recipient_refused (the provider won't pay this account) or beneficiary_limit_reached"
//	@Failure		429		{object}	httpx.ErrorEnvelope	"too_many_requests"
//	@Header			429		{integer}	Retry-After			"Seconds to wait before trying again"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error (the payment provider failed)"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout, or provider_unavailable when Paystack is limiting or failing calls (try again later)"
//	@Router			/v1/beneficiaries [post]
func (h *Handler) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req contracts.CreateBeneficiaryRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	b, err := h.service.Create(r.Context(), p, req)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.Header().Set("Location", "/v1/beneficiaries/"+b.ID.String())
	h.res.Data(w, r, http.StatusCreated, response(b))
}

// handleList godoc
//
//	@Summary		List beneficiaries
//	@ID				listBeneficiaries
//	@Description	The caller's beneficiaries, oldest first, with masked account numbers.
//	@Tags			beneficiaries
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.BeneficiaryListResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/beneficiaries [get]
func (h *Handler) handleList(w http.ResponseWriter, r *http.Request) {
	p, _ := httpx.PrincipalFrom(r.Context())
	list, err := h.service.List(r.Context(), p)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	out := contracts.BeneficiaryListResponse{Beneficiaries: make([]contracts.BeneficiaryResponse, len(list))}
	for i, b := range list {
		out.Beneficiaries[i] = response(b)
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleGet godoc
//
//	@Summary		Get a beneficiary
//	@ID				getBeneficiary
//	@Description	One of the caller's beneficiaries: category, bank, masked account number, account name, narration, date added (created_at), the split rule that pays it (null if none) and its 10 newest transfers. There is no balance: money sent to a beneficiary leaves PaySplit. Another user's, a deleted one or a malformed id is 404.
//	@Tags			beneficiaries
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Beneficiary id"	format(uuid)
//	@Success		200	{object}	httpx.Envelope[contracts.BeneficiaryDetailResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"beneficiary_not_found"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/beneficiaries/{id} [get]
func (h *Handler) handleGet(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	d, err := h.service.Detail(r.Context(), p, id)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, d)
}

// handleUpdate godoc
//
//	@Summary		Update a beneficiary
//	@ID				updateBeneficiary
//	@Description	Changes only the fields sent; at least one is required. A new bank_code or account_number is confirmed with the bank again and replaces the account name; a lookup that fails changes nothing. An empty narration removes it.
//	@Tags			beneficiaries
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string								true	"Beneficiary id"	format(uuid)
//	@Param			body	body		contracts.UpdateBeneficiaryRequest	true	"Fields to change"
//	@Success		200		{object}	httpx.Envelope[contracts.BeneficiaryResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404		{object}	httpx.ErrorEnvelope	"beneficiary_not_found"
//	@Failure		409		{object}	httpx.ErrorEnvelope	"beneficiary_exists"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		422		{object}	httpx.ErrorEnvelope	"account_not_resolved or recipient_refused (a new account the provider won't pay)"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error (the payment provider failed)"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout, or provider_unavailable when Paystack is limiting or failing calls (try again later)"
//	@Router			/v1/beneficiaries/{id} [patch]
func (h *Handler) handleUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	var req contracts.UpdateBeneficiaryRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	b, err := h.service.Update(r.Context(), p, id, req)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, response(b))
}

// handleDelete godoc
//
//	@Summary		Delete a beneficiary
//	@ID				deleteBeneficiary
//	@Description	Removes a beneficiary from the list. Past transfers keep it in their history. One with an active split rule or a pending transfer is 422 beneficiary_in_use.
//	@Tags			beneficiaries
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path	string	true	"Beneficiary id"	format(uuid)
//	@Success		204
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"beneficiary_not_found"
//	@Failure		422	{object}	httpx.ErrorEnvelope	"beneficiary_in_use"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/beneficiaries/{id} [delete]
func (h *Handler) handleDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	if err := h.service.Delete(r.Context(), p, id); err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) id(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrBeneficiaryNotFound)
		return uuid.Nil, false
	}
	return id, true
}
