package contracts

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// WebhookVerifier checks a webhook's signature header against its raw body.
// It returns ErrInvalidSignature for anything that doesn't verify.
type WebhookVerifier interface {
	Verify(body []byte, signature string) error
}

// ErrInvalidSignature means a webhook's signature didn't verify.
var ErrInvalidSignature = NewError(ErrUnauthenticated, "invalid_signature", "the webhook signature did not verify")

// WebhookEvent is one stored event, handed to the handler for its type.
type WebhookEvent struct {
	ID         uuid.UUID
	Provider   string
	Type       string
	Payload    json.RawMessage
	ReceivedAt time.Time
	// Attempt counts from 1.
	Attempt int
}

// WebhookHandler processes one event type. It must be idempotent: an event
// can be delivered again after a failure or a replay, and events can arrive
// out of order. A returned error of a contracts kind is permanent; anything
// else is retried with backoff.
type WebhookHandler interface {
	HandleWebhook(ctx context.Context, event WebhookEvent) error
}

// WebhookHandlerFunc adapts a function to WebhookHandler.
type WebhookHandlerFunc func(ctx context.Context, event WebhookEvent) error

func (f WebhookHandlerFunc) HandleWebhook(ctx context.Context, e WebhookEvent) error {
	return f(ctx, e)
}

type WebhookReceived struct {
	Status string `json:"status" example:"received"`
}
