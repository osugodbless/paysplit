package admin

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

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

// handleStats godoc
//
//	@Summary		Show platform totals
//	@ID				adminStats
//	@Description	Customers registered (closed accounts included), how many passed identity verification and how many haven't, how many accounts are closed, and the salary paid in through PaySplit: the total and count of confirmed salary receipts. Amounts are kobo. Admin accounts aren't counted.
//	@Tags			admin
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.AdminStatsResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/stats [get]
func (h *Handler) handleStats(w http.ResponseWriter, r *http.Request) {
	out, err := h.service.Stats(r.Context())
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleList godoc
//
//	@Summary		List and search customers
//	@ID				adminListUsers
//	@Description	Customers newest first, each with whether they passed identity verification and whether they can receive a test pay-in. payin.block says why not: payin_kyc_required or payin_no_salary_account, the same answer the pay-in itself gives. Admin accounts are never listed.
//	@Description	search matches the email, first name, last name or full name, ignoring case. Pass next_before as before for the next page.
//	@Tags			admin
//	@Produce		json
//	@Security		BearerAuth
//	@Param			search	query		string	false	"Email or name, 1 to 100 characters"	example(ada)
//	@Param			before	query		string	false	"next_before from the previous page"	format(uuid)
//	@Param			limit	query		int		false	"Page size, 1 to 100"					default(20)	minimum(1)	maximum(100)
//	@Success		200		{object}	httpx.Envelope[contracts.AdminUserListResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields)"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/users [get]
func (h *Handler) handleList(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	out, err := h.service.List(r.Context(), q)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

func parseQuery(r *http.Request) (contracts.CustomerQuery, error) {
	query := r.URL.Query()
	v := validator.NewValidator()
	q := contracts.CustomerQuery{Limit: defaultPage}
	if query.Has("search") {
		raw := strings.TrimSpace(query.Get("search"))
		v.Check(raw != "" && utf8.RuneCountInString(raw) <= maxSearch && utf8.ValidString(raw), "search",
			"search must be 1 to 100 characters")
		q.Search = raw
	}
	if raw := query.Get("before"); raw != "" {
		id, err := uuid.Parse(raw)
		v.Check(err == nil, "before", "before must be a user id from next_before")
		q.Before = &id
	}
	if raw := query.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		v.Check(err == nil && n >= 1 && n <= maxPage, "limit", "limit must be a whole number from 1 to 100")
		q.Limit = n
	}
	if !v.Valid() {
		return q, validator.NewValidatorError(v.Errors)
	}
	return q, nil
}

// handleGet godoc
//
//	@Summary		Get a customer
//	@ID				adminGetUser
//	@Description	One customer: profile (phone masked), identity verification status and limits, salary account, whether they can receive a test pay-in and why not, and when the account was closed. Admin accounts and unknown ids are 404.
//	@Tags			admin
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"User id"	format(uuid)
//	@Success		200	{object}	httpx.Envelope[contracts.AdminUserDetail]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"user_not_found"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/users/{id} [get]
func (h *Handler) handleGet(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrUserNotFound)
		return
	}
	out, err := h.service.Get(r.Context(), id)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}
