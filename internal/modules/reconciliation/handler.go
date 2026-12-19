package reconciliation

import (
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Handler struct {
	service  *Service
	verifier contracts.SessionVerifier
	res      *httpx.Responder
}

// handleGet godoc
//
//	@Summary		Show reconciliation results
//	@ID				adminGetReconciliation
//	@Description	The newest 10 reconciliation runs and every open finding, oldest first (at most 100). A run checks that every ledger journal sums to zero, that each account's cached balance equals the sum of its entries, and that each entry's running balance is right, and asks Paystack about every transfer settled in the last 7 days. It runs once a day and when an admin starts one.
//	@Description	A finding is one disagreement, with what the records say it should be (expected) and what was found (actual), in kobo; for a transfer, the amount we recorded and the one Paystack reports (0 when it has no record), with both statuses in detail. It stays open, one row however many runs find it, until a run no longer finds it. Every new and cleared finding is in the audit log.
//	@Tags			admin
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.ReconciliationResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/reconciliation [get]
func (h *Handler) handleGet(w http.ResponseWriter, r *http.Request) {
	out, err := h.service.Overview(r.Context())
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, out)
}

// handleRun godoc
//
//	@Summary		Run reconciliation now
//	@ID				adminRunReconciliation
//	@Description	Runs every check now and returns the run: clean when nothing disagrees, findings when something does, failed when a check couldn't finish (its open findings are kept, not cleared). Only one run happens at a time. The run and each new or cleared finding are audited with the admin as the actor.
//	@Tags			admin
//	@Produce		json
//	@Security		BearerAuth
//	@Success		201	{object}	httpx.Envelope[contracts.ReconciliationRunResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"admin_required"
//	@Failure		409	{object}	httpx.ErrorEnvelope	"reconciliation_running"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/admin/reconciliation/run [post]
func (h *Handler) handleRun(w http.ResponseWriter, r *http.Request) {
	p, _ := httpx.PrincipalFrom(r.Context())
	out, err := h.service.Run(r.Context(), triggerManual, &p.UserID)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusCreated, out)
}
