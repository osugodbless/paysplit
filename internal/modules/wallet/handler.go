package wallet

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
	verifier contracts.SessionVerifier
	res      *httpx.Responder
}

// handleCategories godoc
//
//	@Summary		List wallet categories
//	@ID				listWalletCategories
//	@Description	The categories a wallet can have, in display order.
//	@Tags			wallets
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.WalletCategoriesResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Router			/v1/wallets/categories [get]
func (h *Handler) handleCategories(w http.ResponseWriter, r *http.Request) {
	h.res.Data(w, r, http.StatusOK, contracts.WalletCategoriesResponse{Categories: contracts.WalletCategories})
}

// handleCreate godoc
//
//	@Summary		Create a wallet
//	@ID				createWallet
//	@Description	Creates a wallet with a zero balance, backed by its own ledger account. Name (unique per user, any letter case) and category are required; the target (kobo) and description are optional. A user has at most 20 wallets.
//	@Tags			wallets
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		contracts.CreateWalletRequest	true	"The new wallet"
//	@Success		201		{object}	httpx.Envelope[contracts.WalletResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		409		{object}	httpx.ErrorEnvelope	"wallet_name_taken"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		422		{object}	httpx.ErrorEnvelope	"wallet_limit_reached"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/wallets [post]
func (h *Handler) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req contracts.CreateWalletRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	wallet, err := h.service.Create(r.Context(), p, req)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.Header().Set("Location", "/v1/wallets/"+wallet.ID.String())
	h.res.Data(w, r, http.StatusCreated, walletResponse(wallet))
}

// handleList godoc
//
//	@Summary		List wallets
//	@ID				listWallets
//	@Description	The caller's wallets, oldest first, with balances in kobo from the ledger.
//	@Tags			wallets
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.WalletListResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/wallets [get]
func (h *Handler) handleList(w http.ResponseWriter, r *http.Request) {
	p, _ := httpx.PrincipalFrom(r.Context())
	wallets, err := h.service.List(r.Context(), p)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	out := contracts.WalletListResponse{Wallets: make([]contracts.WalletResponse, len(wallets))}
	for i, wl := range wallets {
		out.Wallets[i] = walletResponse(wl)
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleGet godoc
//
//	@Summary		Get a wallet
//	@ID				getWallet
//	@Description	One of the caller's wallets with its balance, target progress (null without a target), totals allocated and returned, pending amount, linked split rule and the 10 newest ledger entries. All amounts are kobo and come from the ledger. Another user's wallet, a deleted one or a malformed id is 404.
//	@Tags			wallets
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Wallet id"	format(uuid)
//	@Success		200	{object}	httpx.Envelope[contracts.WalletDetailResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"wallet_not_found"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/wallets/{id} [get]
func (h *Handler) handleGet(w http.ResponseWriter, r *http.Request) {
	id, ok := h.walletID(w, r)
	if !ok {
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	detail, err := h.service.Detail(r.Context(), p, id)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, detail)
}

// handleActivity godoc
//
//	@Summary		List wallet activity
//	@ID				listWalletActivity
//	@Description	The wallet's ledger entries, newest first. Amounts are signed kobo: positive came into the wallet. Pass next_before as before for the next page.
//	@Tags			wallets
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string	true	"Wallet id"					format(uuid)
//	@Param			before	query		string	false	"Entry id from next_before"	format(uuid)
//	@Param			limit	query		int		false	"Page size, 1 to 100"		minimum(1)	maximum(100)	default(20)
//	@Success		200		{object}	httpx.Envelope[contracts.WalletActivityResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (before or limit)"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404		{object}	httpx.ErrorEnvelope	"wallet_not_found"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/wallets/{id}/activity [get]
func (h *Handler) handleActivity(w http.ResponseWriter, r *http.Request) {
	id, ok := h.walletID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	v := validator.NewValidator()
	var before *uuid.UUID
	if raw := q.Get("before"); raw != "" {
		b, err := uuid.Parse(raw)
		v.Check(err == nil, "before", "before must be an entry id from next_before")
		before = &b
	}
	limit := defaultActivityPage
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		v.Check(err == nil && n >= 1 && n <= maxActivityPage, "limit", "limit must be a whole number from 1 to 100")
		limit = n
	}
	if !v.Valid() {
		h.res.Error(w, r, validator.NewValidatorError(v.Errors))
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	page, err := h.service.Activity(r.Context(), p, id, before, limit)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, page)
}

// handleUpdate godoc
//
//	@Summary		Update a wallet
//	@ID				updateWallet
//	@Description	Changes only the fields sent; at least one is required. "target_amount": null removes the target; an empty description removes it.
//	@Tags			wallets
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string							true	"Wallet id"	format(uuid)
//	@Param			body	body		contracts.UpdateWalletRequest	true	"Fields to change"
//	@Success		200		{object}	httpx.Envelope[contracts.WalletResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404		{object}	httpx.ErrorEnvelope	"wallet_not_found"
//	@Failure		409		{object}	httpx.ErrorEnvelope	"wallet_name_taken"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/wallets/{id} [patch]
func (h *Handler) handleUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := h.walletID(w, r)
	if !ok {
		return
	}
	var req contracts.UpdateWalletRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	wallet, err := h.service.Update(r.Context(), p, id, req)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, walletResponse(wallet))
}

// handleDelete godoc
//
//	@Summary		Delete a wallet
//	@ID				deleteWallet
//	@Description	Deletes an empty wallet. A wallet with a balance is 422 wallet_not_empty; one with an active split rule or a pending transfer is 422 wallet_in_use. Its ledger history is kept.
//	@Tags			wallets
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path	string	true	"Wallet id"	format(uuid)
//	@Success		204
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"wallet_not_found"
//	@Failure		422	{object}	httpx.ErrorEnvelope	"wallet_not_empty or wallet_in_use"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/wallets/{id} [delete]
func (h *Handler) handleDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := h.walletID(w, r)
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

func (h *Handler) walletID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrWalletNotFound)
		return uuid.Nil, false
	}
	return id, true
}
