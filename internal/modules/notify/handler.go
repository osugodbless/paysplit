package notify

import (
	"context"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

type inbox interface {
	List(ctx context.Context, userID uuid.UUID, in ListInput) (Page, error)
	MarkRead(ctx context.Context, userID, id uuid.UUID) error
	MarkAllRead(ctx context.Context, userID uuid.UUID) error
	Preferences(ctx context.Context, userID uuid.UUID) (contracts.NotificationPreferencesResponse, error)
	SetPreferences(ctx context.Context, userID uuid.UUID, in contracts.UpdateNotificationPreferencesRequest) (contracts.NotificationPreferencesResponse, error)
}

// Handler serves the signed-in user's inbox.
type Handler struct {
	inbox    inbox
	verifier contracts.SessionVerifier
	res      *httpx.Responder
}

// handleList godoc
//
//	@Summary		List notifications
//	@ID				listNotifications
//	@Description	The caller's notifications, newest first. Pass next_cursor from a page as cursor to get the next, older page; it is null on the last page. unread_count covers the whole inbox.
//	@Description	Email verification codes are sent by email only and never appear here.
//	@Tags			notifications
//	@Produce		json
//	@Security		BearerAuth
//	@Param			limit	query		int		false	"Page size, 1 to 100"	default(20)	minimum(1)	maximum(100)
//	@Param			cursor	query		string	false	"next_cursor from the previous page"
//	@Param			unread	query		bool	false	"Only unread notifications"	default(false)
//	@Success		200		{object}	httpx.Envelope[contracts.NotificationPage]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input: limit, cursor or unread (see fields)"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/notifications [get]
func (h *Handler) handleList(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	in, err := listInput(r)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	page, err := h.inbox.List(r.Context(), p.UserID, in)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	out := contracts.NotificationPage{Notifications: make([]contracts.NotificationResponse, 0, len(page.Entries)), UnreadCount: page.Unread}
	for _, e := range page.Entries {
		out.Notifications = append(out.Notifications, contracts.NotificationResponse{
			ID: e.ID.String(), Type: e.Type, Title: e.Title, Body: e.Body, CreatedAt: e.CreatedAt, ReadAt: e.ReadAt,
		})
	}
	if page.NextCursor != "" {
		out.NextCursor = &page.NextCursor
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// listInput reads the query. Unknown parameters are ignored.
func listInput(r *http.Request) (ListInput, error) {
	q := r.URL.Query()
	in := ListInput{Cursor: q.Get("cursor")}
	v := validator.NewValidator()
	if s := q.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			v.AddError("limit", "Limit must be a whole number between 1 and 100")
		}
		in.Limit = n
	}
	if s := q.Get("unread"); s != "" {
		b, err := strconv.ParseBool(s)
		if err != nil {
			v.AddError("unread", "Unread must be true or false")
		}
		in.UnreadOnly = b
	}
	if !v.Valid() {
		return ListInput{}, validator.NewValidatorError(v.Errors)
	}
	return in, nil
}

// handleMarkRead godoc
//
//	@Summary		Mark a notification read
//	@ID				markNotificationRead
//	@Description	Marks one of the caller's notifications read. Marking it again changes nothing and keeps the first read time. Another user's notification is not found.
//	@Tags			notifications
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path	string	true	"Notification id"	format(uuid)
//	@Success		204
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		404	{object}	httpx.ErrorEnvelope	"notification_not_found"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/notifications/{id}/read [post]
func (h *Handler) handleMarkRead(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.res.Error(w, r, contracts.ErrNotificationNotFound)
		return
	}
	if err := h.inbox.MarkRead(r.Context(), p.UserID, id); err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleMarkAllRead godoc
//
//	@Summary		Mark all notifications read
//	@ID				markAllNotificationsRead
//	@Description	Marks every unread notification of the caller read.
//	@Tags			notifications
//	@Produce		json
//	@Security		BearerAuth
//	@Success		204
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/notifications/read-all [post]
func (h *Handler) handleMarkAllRead(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.inbox.MarkAllRead(r.Context(), p.UserID); err != nil {
		h.res.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleGetPreferences godoc
//
//	@Summary		Get notification preferences
//	@ID				getNotificationPreferences
//	@Description	Every kind of notice, in the order settings show them, with whether it is emailed. Optional notices (salary received, disbursement receipts, split reminders, monthly summaries) are emailed until switched off. Mandatory notices (security, service and account notices) are always emailed. Every notice also appears in the inbox, whatever its preference, and preferences never change how money moves.
//	@Tags			notifications
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.NotificationPreferencesResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/notifications/preferences [get]
func (h *Handler) handleGetPreferences(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	out, err := h.inbox.Preferences(r.Context(), p.UserID)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleSetPreferences godoc
//
//	@Summary		Change notification preferences
//	@ID				updateNotificationPreferences
//	@Description	Switches email on or off for the notices named; the others keep their setting. All changes apply or none do. Only optional notices can be switched off: salary_received, disbursement_receipt, split_reminder and monthly_summary. Switching a mandatory notice off is refused (422 notification_mandatory); switching one on changes nothing. Returns every preference.
//	@Tags			notifications
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		contracts.UpdateNotificationPreferencesRequest	true	"The notices to change"
//	@Success		200		{object}	httpx.Envelope[contracts.NotificationPreferencesResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input: an empty list, an unknown type or a type named twice"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		422		{object}	httpx.ErrorEnvelope	"notification_mandatory: a mandatory notice can't be switched off"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/notifications/preferences [put]
func (h *Handler) handleSetPreferences(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var req contracts.UpdateNotificationPreferencesRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	out, err := h.inbox.SetPreferences(r.Context(), p.UserID, req)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

func (h *Handler) principal(w http.ResponseWriter, r *http.Request) (contracts.Principal, bool) {
	p, ok := httpx.PrincipalFrom(r.Context())
	if !ok {
		h.res.Error(w, r, contracts.ErrUnauthenticated)
	}
	return p, ok
}

func (h *Handler) RegisterRoutes(mux httpx.Routes) {
	authed := httpx.RequireCustomer(h.verifier, h.res)
	mux.Handle("GET /v1/notifications", authed(http.HandlerFunc(h.handleList)))
	mux.Handle("GET /v1/notifications/preferences", authed(http.HandlerFunc(h.handleGetPreferences)))
	mux.Handle("PUT /v1/notifications/preferences", authed(http.HandlerFunc(h.handleSetPreferences)))
	mux.Handle("POST /v1/notifications/{id}/read", authed(http.HandlerFunc(h.handleMarkRead)))
	mux.Handle("POST /v1/notifications/read-all", authed(http.HandlerFunc(h.handleMarkAllRead)))
}
