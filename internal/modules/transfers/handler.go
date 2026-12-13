package transfers

import (
	"net/http"
	"strconv"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Handler struct {
	service  *Service
	sessions contracts.SessionVerifier
	res      *httpx.Responder
}

// handleReconcile godoc
//
//	@Summary		Reconcile uncertain transfers now
//	@ID				reconcileTransfers
//	@Description	Runs one reconciling pass at once, as the background reconciler does every 30 seconds: up to 5 beneficiary transfers due a check (sending, submitted or unknown) are verified with Paystack (GET /transfer/verify/{reference}) and acted on.
//	@Description	A final status settles the transfer and its split item (settled). One still in progress is checked again later (waiting). One Paystack has no record of 10 minutes after sending never arrived: it is sent again under a new reference (retried), or after 3 attempts its money goes back to the salary account (released). A provider that can't be reached is counted in errors and checked again later.
//	@Description	Where Paystack's amount or status disagrees with PaySplit's record, nothing changes: the transfer is listed in mismatches, recorded and logged for a person to look at. Amounts are kobo. Safe to call again at any time: a transfer is never sent twice. Audited as transfers.reconciled.
//	@Tags			admin
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.ReconcileResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/transfers/reconcile [post]
func (h *Handler) handleReconcile(w http.ResponseWriter, r *http.Request) {
	out, err := h.service.Reconcile(r.Context(), tickBatch)
	if err != nil {
		// Each failed check is counted in out.Errors and runs again later.
		h.service.log.WarnContext(r.Context(), "reconcile on request", "error", err)
	}
	if err := r.Context().Err(); err != nil {
		h.res.Error(w, r, err)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	if err := h.service.auditor.Record(r.Context(), contracts.AuditEvent{ActorType: contracts.ActorAdmin, ActorID: p.UserID,
		Action: "transfers.reconciled", Metadata: map[string]string{
			"checked": strconv.Itoa(out.Checked), "settled": strconv.Itoa(out.Settled), "waiting": strconv.Itoa(out.Waiting),
			"retried": strconv.Itoa(out.Retried), "released": strconv.Itoa(out.Released), "errors": strconv.Itoa(out.Errors),
			"mismatches": strconv.Itoa(len(out.Mismatches))}}); err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}
