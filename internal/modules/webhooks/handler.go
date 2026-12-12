package webhooks

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Handler struct {
	service *Service
	res     *httpx.Responder
	log     *slog.Logger
}

// handlePaystack godoc
//
//	@Summary		Receive a Paystack webhook
//	@ID				receivePaystackWebhook
//	@Description	Paystack calls this; clients don't. The paystack-signature header (t=<unix seconds>,v1=<key id>:<hex>) must hold an HMAC-SHA512 of "<t>.<raw body>" keyed with the webhook secret, with t within 300 seconds of now. The signature is checked on the raw body before anything is parsed; a bad or missing one is 401. A verified event is stored once and answered 200 at once; it is processed afterwards, and a repeat delivery is answered 200 and changes nothing. Bodies are limited to 1 MiB.
//	@Tags			webhooks
//	@Accept			json
//	@Produce		json
//	@Param			paystack-signature	header		string									true	"t=<unix seconds>,v1=<key id>:<128 hex characters>"
//	@Param			body				body		object									true	"Paystack event, e.g. {\"event\": \"transfer.success\", \"data\": {...}}"
//	@Success		200					{object}	httpx.Envelope[contracts.WebhookReceived]
//	@Failure		400					{object}	httpx.ErrorEnvelope	"invalid_input (verified, but not a JSON event)"
//	@Failure		401					{object}	httpx.ErrorEnvelope	"invalid_signature"
//	@Failure		413					{object}	httpx.ErrorEnvelope	"body_too_large"
//	@Failure		500					{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503					{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/webhooks/paystack [post]
func (h *Handler) handlePaystack(w http.ResponseWriter, r *http.Request) {
	body, err := httpx.ReadBody(w, r)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	err = h.service.Receive(r.Context(), ProviderPaystack, body, r.Header.Get("paystack-signature"))
	if errors.Is(err, contracts.ErrInvalidSignature) {
		h.log.Warn("webhook refused: signature did not verify", "provider", ProviderPaystack)
	}
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, contracts.WebhookReceived{Status: "received"})
}
