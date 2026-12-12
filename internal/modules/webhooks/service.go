package webhooks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

type Service struct {
	store     *store
	verifiers map[string]contracts.WebhookVerifier
	handlers  map[string]contracts.WebhookHandler
	clock     contracts.Clock
	newID     contracts.IDGenerator
	log       *slog.Logger
	// wake nudges the worker after a new event is stored.
	wake chan struct{}
}

func (s *Service) now() time.Time { return s.clock.Now().UTC().Truncate(time.Microsecond) }

// Handle registers the handler for one provider's event type. Call it while
// wiring, before serving; a second handler for the same type is an error.
func (s *Service) Handle(provider, eventType string, h contracts.WebhookHandler) error {
	k := provider + "/" + eventType
	if _, dup := s.handlers[k]; dup {
		return fmt.Errorf("webhooks: %s already has a handler", k)
	}
	s.handlers[k] = h
	return nil
}

// Receive verifies a webhook on its raw body, then stores it once. Nothing
// is parsed before the signature verifies. Processing happens later, in the
// worker; a duplicate delivery is accepted and changes nothing.
func (s *Service) Receive(ctx context.Context, provider string, body []byte, signature string) error {
	v, ok := s.verifiers[provider]
	if !ok {
		return contracts.ErrNotFound
	}
	if err := v.Verify(body, signature); err != nil {
		return err
	}
	var env struct {
		Event string          `json:"event"`
		Data  json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil || env.Event == "" || len(env.Event) > 100 {
		return validator.NewValidatorError(map[string]string{"event": "must be a JSON body with an event name"})
	}
	id, err := s.newID()
	if err != nil {
		return fmt.Errorf("webhook event id: %w", err)
	}
	e := newEvent{ID: id, Provider: provider, Key: eventKey(env.Event, env.Data, body), Type: env.Event,
		Payload: body, ReceivedAt: s.now()}
	stored, err := s.store.insert(ctx, e)
	if err != nil {
		return err
	}
	if stored {
		s.log.Info("webhook stored", "provider", provider, "event_type", env.Event, "event_id", e.ID)
		select {
		case s.wake <- struct{}{}:
		default:
		}
	} else {
		s.log.Info("webhook duplicate ignored", "provider", provider, "event_type", env.Event)
	}
	return nil
}

// eventKey identifies an event across deliveries: its type and the id of
// the object it is about, or a hash of the whole body when there is no id.
func eventKey(eventType string, data json.RawMessage, body []byte) string {
	var obj struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(data, &obj) == nil && len(obj.ID) > 0 {
		var n json.Number
		d := json.NewDecoder(bytes.NewReader(obj.ID))
		d.UseNumber()
		if d.Decode(&n) == nil {
			if _, err := strconv.ParseInt(n.String(), 10, 64); err == nil {
				return eventType + ":" + n.String()
			}
		}
		var str string
		if json.Unmarshal(obj.ID, &str) == nil && str != "" && len(str) <= 150 {
			return eventType + ":" + str
		}
	}
	sum := sha256.Sum256(body)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Replay queues a failed event to be processed again.
func (s *Service) Replay(ctx context.Context, id uuid.UUID) error {
	ok, err := s.store.replay(ctx, id, s.now())
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("webhook event %s is not failed: %w", id, contracts.ErrNotFound)
	}
	return nil
}

func sortByReceived(events []contracts.WebhookEvent) {
	slices.SortFunc(events, func(a, b contracts.WebhookEvent) int {
		if c := a.ReceivedAt.Compare(b.ReceivedAt); c != 0 {
			return c
		}
		return bytes.Compare(a.ID[:], b.ID[:])
	})
}
