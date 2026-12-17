package admin

import (
	"net/http"
	"strconv"
	"strings"
	"time"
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

// lagos is the time zone the from and to days are read in.
var lagos = time.FixedZone("WAT", 60*60)

// handleListSalary godoc
//
//	@Summary		List salary transactions
//	@ID				adminListSalaryTransactions
//	@Description	Every confirmed salary receipt on the platform, newest first, with its customer, amount (kobo), Paystack reference, when it was paid and recorded, and the split that took it: status, where the money went and how many rules succeeded, are pending, failed or were skipped. split is null while the receipt is unsplit.
//	@Description	Filter by customer (user_id), by the day it was paid (from and to, Lagos time, both inclusive) and by split status (unsplit or split), or search part of the reference. Pass next_before as before for the next page.
//	@Tags			admin
//	@Produce		json
//	@Security		BearerAuth
//	@Param			user_id	query		string	false	"Customer id"								format(uuid)
//	@Param			from	query		string	false	"First day paid, YYYY-MM-DD in Lagos time"	format(date)
//	@Param			to		query		string	false	"Last day paid, YYYY-MM-DD in Lagos time"	format(date)
//	@Param			status	query		string	false	"Split status"								Enums(unsplit, split)
//	@Param			search	query		string	false	"Part of the reference, 1 to 100 characters"
//	@Param			before	query		string	false	"next_before from the previous page"	format(uuid)
//	@Param			limit	query		int		false	"Page size, 1 to 100"					default(20)	minimum(1)	maximum(100)
//	@Success		200		{object}	httpx.Envelope[contracts.AdminSalaryTransactionList]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields)"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/salary-transactions [get]
func (h *Handler) handleListSalary(w http.ResponseWriter, r *http.Request) {
	q, err := parseIncomeQuery(r)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	out, err := h.service.SalaryTransactions(r.Context(), q)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

func parseIncomeQuery(r *http.Request) (contracts.IncomeQuery, error) {
	query := r.URL.Query()
	v := validator.NewValidator()
	q := contracts.IncomeQuery{Limit: defaultPage}
	q.UserID = parseID(v, query.Get("user_id"), "user_id", "user_id must be a user id")
	q.Before = parseID(v, query.Get("before"), "before", "before must be a salary transaction id from next_before")
	q.From = parseDay(v, query.Get("from"), "from", 0)
	q.To = parseDay(v, query.Get("to"), "to", 1)
	if q.From != nil && q.To != nil {
		v.Check(q.From.Before(*q.To), "to", "to must be on or after from")
	}
	if raw := query.Get("status"); raw != "" {
		v.Check(raw == contracts.IncomeUnsplit || raw == contracts.IncomeSplit, "status", "status must be unsplit or split")
		q.SplitStatus = raw
	}
	if query.Has("search") {
		raw := strings.TrimSpace(query.Get("search"))
		v.Check(raw != "" && utf8.RuneCountInString(raw) <= maxSearch && utf8.ValidString(raw), "search",
			"search must be 1 to 100 characters")
		q.Search = raw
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

func parseID(v *validator.Validator, raw, field, msg string) *uuid.UUID {
	if raw == "" {
		return nil
	}
	id, err := uuid.Parse(raw)
	v.Check(err == nil, field, msg)
	return &id
}

// parseDay reads a Lagos day and moves it on by days.
func parseDay(v *validator.Validator, raw, field string, days int) *time.Time {
	if raw == "" {
		return nil
	}
	d, err := time.ParseInLocation(time.DateOnly, raw, lagos)
	v.Check(err == nil, field, field+" must be a date, YYYY-MM-DD")
	if err != nil {
		return nil
	}
	t := d.AddDate(0, 0, days)
	return &t
}

// handleGetSalary godoc
//
//	@Summary		Get a salary transaction
//	@ID				adminGetSalaryTransaction
//	@Description	One salary receipt with its customer, Paystack details (reference, transaction id, channel) and the split that took it: every rule in the order it ran, with the rule and destination as they were then, so later edits or deletions don't change it. Each rule shows its method and value, what it asked for, what it got, and its status (successful, pending, failed or skipped) with the skip or failure reason, and a beneficiary payout's latest transfer attempt.
//	@Description	split is null while the receipt is unsplit.
//	@Tags			admin
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Salary transaction id"	format(uuid)
//	@Success		200	{object}	httpx.Envelope[contracts.AdminSalaryTransactionDetail]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"salary_income_not_found"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/salary-transactions/{id} [get]
func (h *Handler) handleGetSalary(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrSalaryIncomeNotFound)
		return
	}
	out, err := h.service.SalaryTransaction(r.Context(), id)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleConfiguration godoc
//
//	@Summary		Get a customer's configuration
//	@ID				adminGetUserConfiguration
//	@Description	How a customer has set up their salary: wallets with balances (kobo), beneficiaries with only the last four digits of each account number, and every split rule they have had with its destination, method, value (kobo for fixed, basis points for percentage), priority and status (draft, active or paused).
//	@Description	Deleted rules are listed after the live ones with deleted_at set; a rule whose wallet or beneficiary was deleted has a null destination name. Admin accounts and unknown ids are 404.
//	@Tags			admin
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"User id"	format(uuid)
//	@Success		200	{object}	httpx.Envelope[contracts.AdminUserConfiguration]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"user_not_found"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/users/{id}/configuration [get]
func (h *Handler) handleConfiguration(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrUserNotFound)
		return
	}
	out, err := h.service.Configuration(r.Context(), id)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleSplits godoc
//
//	@Summary		List a customer's splits
//	@ID				adminListUserSplits
//	@Description	A customer's split runs, newest first: what triggered each, its status, the salary it split (base, kobo), where the money went and how many rules succeeded, are pending, failed or were skipped. Open a run's income_id under /v1/admin/salary-transactions/{id} to see each rule as it ran, with skip and failure reasons.
//	@Description	Pass next_before as before for the next page. Admin accounts and unknown ids are 404.
//	@Tags			admin
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string	true	"User id"								format(uuid)
//	@Param			before	query		string	false	"next_before from the previous page"	format(uuid)
//	@Param			limit	query		int		false	"Page size, 1 to 100"					default(20)	minimum(1)	maximum(100)
//	@Success		200		{object}	httpx.Envelope[contracts.SplitRunListResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields)"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		404		{object}	httpx.ErrorEnvelope	"user_not_found"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/users/{id}/splits [get]
func (h *Handler) handleSplits(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrUserNotFound)
		return
	}
	query := r.URL.Query()
	v := validator.NewValidator()
	before := parseID(v, query.Get("before"), "before", "before must be a split id from next_before")
	limit := defaultPage
	if raw := query.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		v.Check(err == nil && n >= 1 && n <= maxPage, "limit", "limit must be a whole number from 1 to 100")
		limit = n
	}
	if !v.Valid() {
		h.res.Error(w, r, validator.NewValidatorError(v.Errors))
		return
	}
	out, err := h.service.Splits(r.Context(), id, before, limit)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}
