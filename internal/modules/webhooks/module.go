// Package webhooks receives provider webhooks: it verifies each on its raw
// body, stores it once, and hands it to the handler a module registered for
// its type, retrying failures with backoff.
package webhooks

import (
	"log/slog"
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

// ProviderPaystack is the provider name in routes and stored events.
const ProviderPaystack = "paystack"

type Deps struct {
	DB database.Querier
	// Verifiers maps a provider name to its signature check.
	Verifiers map[string]contracts.WebhookVerifier
	Clock     contracts.Clock
	IDs       contracts.IDGenerator
	Responder *httpx.Responder
	Log       *slog.Logger
}

type Module struct {
	service *Service
	handler *Handler
	worker  *Worker
}

func New(d Deps) *Module {
	s := &Service{store: &store{db: d.DB}, verifiers: d.Verifiers, handlers: map[string]contracts.WebhookHandler{},
		clock: d.Clock, newID: d.IDs, log: d.Log, wake: make(chan struct{}, 1)}
	return &Module{service: s, handler: &Handler{service: s, res: d.Responder, log: d.Log}, worker: &Worker{s: s, log: d.Log}}
}

// Handle registers the handler for one provider's event type.
func (m *Module) Handle(provider, eventType string, h contracts.WebhookHandler) error {
	return m.service.Handle(provider, eventType, h)
}

func (m *Module) Worker() *Worker { return m.worker }

func (m *Module) Service() *Service { return m.service }

func (m *Module) RegisterRoutes(mux httpx.Routes) {
	mux.Handle("POST /v1/webhooks/paystack", http.HandlerFunc(m.handler.handlePaystack))
}
