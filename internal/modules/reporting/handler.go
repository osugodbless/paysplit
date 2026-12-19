package reporting

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

// lagos is the time zone date filters are read in.
var lagos = time.FixedZone("WAT", 60*60)

type Handler struct {
	service  *Service
	sessions contracts.SessionVerifier
	res      *httpx.Responder
}

// handleList godoc
//
//	@Summary		List transactions
//	@ID				listTransactions
//	@Description	The caller's money movements in one list, newest first: salary received, wallet allocations and beneficiary transfers. Each shows its reference, description, type, category, source, destination, when it happened, amount (kobo: 2000000 is ₦20,000.00) and status.
//	@Description	status is pending while a beneficiary transfer settles, retrying while one that never reached the bank is sent again (its reference is the latest attempt's), then successful, failed or reversed. Failed and reversed transfers stay listed. A repeated provider event never adds a row.
//	@Description	Filters combine: type, status, destination_id (a wallet or beneficiary), from and to (dates in Lagos time, both inclusive) and search (part of a reference or description, ignoring case). Pass next_before as before for the next page.
//	@Tags			transactions
//	@Produce		json
//	@Security		BearerAuth
//	@Param			type			query		string	false	"Transaction type"						Enums(salary_received, wallet_allocation, beneficiary_transfer)
//	@Param			status			query		string	false	"Status"								Enums(pending, retrying, successful, failed, reversed)
//	@Param			destination_id	query		string	false	"Wallet or beneficiary id"				format(uuid)
//	@Param			from			query		string	false	"First day, YYYY-MM-DD in Lagos time"	format(date)
//	@Param			to				query		string	false	"Last day, YYYY-MM-DD in Lagos time"	format(date)
//	@Param			search			query		string	false	"Part of a reference or description, 1 to 100 characters"
//	@Param			before			query		string	false	"Transaction id from next_before"	format(uuid)
//	@Param			limit			query		int		false	"Page size, 1 to 100"				minimum(1)	maximum(100)	default(20)
//	@Success		200				{object}	httpx.Envelope[contracts.TransactionListResponse]
//	@Failure		400				{object}	httpx.ErrorEnvelope	"invalid_input (see fields)"
//	@Failure		401				{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403				{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500				{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503				{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/transactions [get]
func (h *Handler) handleList(w http.ResponseWriter, r *http.Request) {
	f, errs := parseFilter(r)
	if errs != nil {
		h.res.Error(w, r, validator.NewValidatorError(errs))
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	out, err := h.service.List(r.Context(), p.UserID, f)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

func parseFilter(r *http.Request) (contracts.TransactionFilter, map[string]string) {
	q := r.URL.Query()
	v := validator.NewValidator()
	f := contracts.TransactionFilter{Limit: defaultPage}
	if raw := q.Get("type"); raw != "" {
		f.Type = contracts.TransactionType(raw)
		v.Check(types[f.Type], "type", "type must be salary_received, wallet_allocation or beneficiary_transfer")
	}
	if raw := q.Get("status"); raw != "" {
		f.Status = contracts.TransactionStatus(raw)
		v.Check(statuses[f.Status], "status", "status must be pending, retrying, successful, failed or reversed")
	}
	f.DestinationID = parseID(v, q.Get("destination_id"), "destination_id", "destination_id must be a wallet or beneficiary id")
	f.Before = parseID(v, q.Get("before"), "before", "before must be a transaction id from next_before")
	f.From = parseDay(v, q.Get("from"), "from", 0)
	f.To = parseDay(v, q.Get("to"), "to", 1)
	if f.From != nil && f.To != nil {
		v.Check(f.From.Before(*f.To), "to", "to must be on or after from")
	}
	if raw := q.Get("search"); q.Has("search") {
		v.Check(raw != "" && utf8.RuneCountInString(raw) <= maxSearch && utf8.ValidString(raw), "search",
			"search must be 1 to 100 characters")
		f.Search = raw
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		v.Check(err == nil && n >= 1 && n <= maxPage, "limit", "limit must be a whole number from 1 to 100")
		f.Limit = n
	}
	if !v.Valid() {
		return f, v.Errors
	}
	return f, nil
}

func parseID(v *validator.Validator, raw, field, msg string) *uuid.UUID {
	if raw == "" {
		return nil
	}
	id, err := uuid.Parse(raw)
	v.Check(err == nil, field, msg)
	return &id
}

// parseDay reads a Lagos date and returns its start, plus days.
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

// handleGet godoc
//
//	@Summary		Get a transaction
//	@ID				getTransaction
//	@Description	One of the caller's transactions with everything known about it: reference, type, amount (kobo), fee (always 0), status, when it happened and last changed, source and destination, the split and rule it came from, Paystack's reference (the transfer code for a transfer, the payment id for salary) and, when it failed or was reversed, why and what happens next.
//	@Description	A transfer whose outcome Paystack hasn't confirmed shows pending or retrying, never failed. receipt_available is true once it is successful.
//	@Tags			transactions
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Transaction id"	format(uuid)
//	@Success		200	{object}	httpx.Envelope[contracts.TransactionDetail]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"transaction_not_found: not the caller's, or no such transaction"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/transactions/{id} [get]
func (h *Handler) handleGet(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrTransactionNotFound)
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

// handleReceipt godoc
//
//	@Summary		Get a receipt
//	@ID				getTransactionReceipt
//	@Description	The receipt of one of the caller's successful transactions: reference, Paystack's reference, type, description, amount and fee (kobo), status, source, destination, when it happened and completed, and the ledger journal it was checked against. The amount is checked against that journal each time a receipt is issued; one that doesn't match is never issued.
//	@Description	Pending, retrying, failed and reversed transactions have no receipt (422 receipt_unavailable).
//	@Tags			transactions
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Transaction id"	format(uuid)
//	@Success		200	{object}	httpx.Envelope[contracts.TransactionReceipt]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"transaction_not_found: not the caller's, or no such transaction"
//	@Failure		422	{object}	httpx.ErrorEnvelope	"receipt_unavailable: not successful"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/transactions/{id}/receipt [get]
func (h *Handler) handleReceipt(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrTransactionNotFound)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	out, err := h.service.Receipt(r.Context(), p.UserID, id)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleDashboard godoc
//
//	@Summary		Get the dashboard
//	@ID				getDashboard
//	@Description	A summary of the caller's money, read in one consistent snapshot. The salary account with its details and balance (kobo: 50000000 is ₦500,000.00), every wallet and the total they hold, and the salary left in the salary account.
//	@Description	For the period (a calendar month in Lagos time, this month unless month is given): salary received, what splits moved into wallets, and what beneficiary transfers Paystack confirmed. Wallet allocations and transfers are never counted as money received, and a pending, failed or reversed transfer is never counted as allocated: transfers still waiting are shown apart in pending_transfers.
//	@Description	expected holds the next expected salary and split dates, worked out from the salary day on the profile. They are estimates, not confirmed payments. run_now says whether Run Now can split salary that is waiting, and prompts lists the steps still to take, most important first. recent_activity is the five newest transactions.
//	@Tags			dashboard
//	@Produce		json
//	@Security		BearerAuth
//	@Param			month	query		string	false	"The month for the period totals, YYYY-MM in Lagos time; this month when left out"
//	@Success		200		{object}	httpx.Envelope[contracts.DashboardResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input: month is not YYYY-MM"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/dashboard [get]
func (h *Handler) handleDashboard(w http.ResponseWriter, r *http.Request) {
	var month time.Time
	if raw := r.URL.Query().Get("month"); raw != "" {
		m, err := time.ParseInLocation("2006-01", raw, lagos)
		if err != nil {
			h.res.Error(w, r, validator.NewValidatorError(map[string]string{"month": "month must be YYYY-MM"}))
			return
		}
		month = m
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	out, err := h.service.Dashboard(r.Context(), p, month)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleStatement godoc
//
//	@Summary		Download a statement
//	@ID				getStatement
//	@Description	The caller's transactions from one day to another (Lagos time, both included), oldest first, as a CSV or PDF file to download. Without from and to it covers this month up to today; a statement covers at most 366 days and 5,000 transactions.
//	@Description	Columns: date, time, reference, type, status, description, category, source, destination, amount_kobo, amount_ngn, provider_reference, rule, failure_reason, journal_id. After the transactions come lines with type total: salary received, allocated to wallets, sent to beneficiaries, total allocated (only what succeeded), and transfers still waiting, which are not counted.
//	@Description	Every successful transaction is checked against the ledger journal that moved it before the file is made; a statement that disagrees with the ledger is never issued (500). Cells that would start with =, +, -, @ are prefixed with ' so spreadsheets don't run them.
//	@Description	format=pdf gives the same transactions and totals as an A4 landscape document: date, reference, type, description, wallet or beneficiary, status and amount in naira, with failed and reversed lines marked, then the totals.
//	@Tags			transactions
//	@Produce		text/csv
//	@Produce		application/pdf
//	@Produce		json
//	@Security		BearerAuth
//	@Param			from	query		string				false	"First day, YYYY-MM-DD in Lagos time; the first of this month when left out"	format(date)
//	@Param			to		query		string				false	"Last day, YYYY-MM-DD in Lagos time; today when left out"						format(date)
//	@Param			format	query		string				false	"File format"																	Enums(csv, pdf)	default(csv)
//	@Success		200		{string}	string				"The statement, as CSV or PDF (Content-Disposition: attachment)"
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input: a bad date, to before from, more than 366 days, or a format other than csv or pdf"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		422		{object}	httpx.ErrorEnvelope	"statement_too_large: more than 5,000 transactions"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/statements [get]
func (h *Handler) handleStatement(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	v := validator.NewValidator()
	from, to := parseDay(v, q.Get("from"), "from", 0), parseDay(v, q.Get("to"), "to", 0)
	format := q.Get("format")
	if format == "" {
		format = "csv"
	}
	v.Check(format == "csv" || format == "pdf", "format", "format must be csv or pdf")
	if !v.Valid() {
		h.res.Error(w, r, v)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	st, err := h.service.Statement(r.Context(), p.UserID, from, to)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	var body bytes.Buffer
	write, contentType := st.writeCSV, "text/csv; charset=utf-8"
	if format == "pdf" {
		write, contentType = st.writePDF, "application/pdf"
	}
	if err := write(&body); err != nil {
		h.res.Error(w, r, fmt.Errorf("write statement: %w", err))
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+st.filename(format)+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body.Bytes())
}

// handleRunNotices godoc
//
//	@Summary		Send scheduled notices now
//	@ID				runScheduledNotices
//	@Description	Sends the next batch of scheduled notices at once, as the background sender does every 15 minutes. Dates are in Lagos time.
//	@Description	monthly_summaries covers last month: every user with a successful movement in it is told what arrived and what was split. split_reminders covers tomorrow: every user whose salary day is tomorrow and who has an active rule is reminded. A salary day the month doesn't have falls on its last day.
//	@Description	Each call handles up to 100 users per notice; call again until both are done. Safe to call at any time and from several places: each user gets each notice once. Users who switched a notice off still see it in their inbox but get no email. Audited as notices.sent.
//	@Tags			admin
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.NoticeRunResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/notices/run [post]
func (h *Handler) handleRunNotices(w http.ResponseWriter, r *http.Request) {
	p, ok := httpx.PrincipalFrom(r.Context())
	if !ok {
		h.res.Error(w, r, contracts.ErrUnauthenticated)
		return
	}
	var out contracts.NoticeRunResponse
	err := h.service.uow.Do(r.Context(), func(ctx context.Context) error {
		var err error
		if out, err = h.service.SendNotices(ctx, noticeBatch); err != nil {
			return err
		}
		return h.service.auditor.Record(ctx, contracts.AuditEvent{ActorType: contracts.ActorAdmin, ActorID: p.UserID,
			Action: "notices.sent", Metadata: map[string]string{
				"summary_month": out.MonthlySummaries.Period, "summaries": strconv.Itoa(out.MonthlySummaries.Sent),
				"reminder_date": out.SplitReminders.Period, "reminders": strconv.Itoa(out.SplitReminders.Sent)}})
	})
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}
