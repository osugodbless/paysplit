package transfers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// Provider events that report a transfer's outcome. Each is only a prompt
// to verify: the status that counts is the provider's, fetched by reference.
const (
	EventSucceeded = "transfer.success"
	EventFailed    = "transfer.failed"
	EventReversed  = "transfer.reversed"
)

// HandleWebhook settles the transfer an outcome event names, by the status
// the provider reports for it now. Events for references PaySplit didn't
// send are ignored.
func (s *Service) HandleWebhook(ctx context.Context, e contracts.WebhookEvent) error {
	var body struct {
		Data struct {
			Reference string `json:"reference"`
		} `json:"data"`
	}
	if err := json.Unmarshal(e.Payload, &body); err != nil {
		return fmt.Errorf("transfer outcome: %w: %w", contracts.ErrInvalidInput, err)
	}
	ref := body.Data.Reference
	if ref == "" || len(ref) > 100 {
		return fmt.Errorf("transfer outcome: %w: no usable reference", contracts.ErrInvalidInput)
	}
	t, err := s.store.byReference(ctx, ref, false)
	if err != nil {
		return err
	}
	if t == nil {
		s.log.InfoContext(ctx, "transfer event ignored: unknown reference", "event_id", e.ID, "event_type", e.Type)
		return nil
	}
	v, err := s.verifier.VerifyTransfer(ctx, ref)
	if err != nil {
		return fmt.Errorf("transfer outcome: %w", err)
	}
	if v.Reference != ref {
		return fmt.Errorf("transfer outcome: the provider answered for another reference")
	}
	return s.apply(ctx, ref, v)
}

// apply moves the transfer to the provider's status and settles its split
// item. A transfer only moves forward: success, then possibly reversal; a
// failure or reversal is final. A status that would go back is logged and
// left alone.
func (s *Service) apply(ctx context.Context, ref string, v contracts.TransferResult) error {
	return s.uow.Do(ctx, func(ctx context.Context) error {
		t, err := s.store.byReference(ctx, ref, true)
		if err != nil {
			return err
		}
		if t == nil {
			return fmt.Errorf("transfer %s vanished", ref)
		}
		if v.Amount != t.Amount {
			s.log.ErrorContext(ctx, "transfer amount differs at the provider", "transfer_id", t.ID,
				"amount", t.Amount, "provider_amount", v.Amount)
			return fmt.Errorf("transfer %s: %w: the provider reports %d kobo, not %d", t.ID, contracts.ErrConflict, v.Amount, t.Amount)
		}
		if v.TransferCode != "" {
			t.TransferCode = &v.TransferCode
		}
		from := t.Status
		inFlight := from == StatusSending || from == StatusSubmitted || from == StatusUnknown
		switch {
		case v.Status == contracts.TransferSucceeded && inFlight:
			return s.settle(ctx, t, StatusSuccessful, "transfer.successful", func() error {
				return s.outcomes.PayoutSucceeded(ctx, t.ItemID)
			})
		case v.Status == contracts.TransferFailed && inFlight:
			return s.fail(ctx, t, from, contracts.PayoutProviderFailed, nil)
		case v.Status == contracts.TransferReversed && (inFlight || from == StatusSuccessful):
			return s.settle(ctx, t, StatusReversed, "transfer.reversed", func() error {
				return s.outcomes.PayoutReversed(ctx, t.ItemID)
			})
		case v.Status == contracts.TransferSucceeded && (from == StatusSuccessful || from == StatusReversed),
			v.Status == contracts.TransferFailed && from == StatusFailed,
			v.Status == contracts.TransferReversed && (from == StatusReversed || from == StatusFailed):
			return nil
		case v.Status == contracts.TransferSucceeded || v.Status == contracts.TransferFailed || v.Status == contracts.TransferReversed:
			s.log.ErrorContext(ctx, "transfer outcome conflicts with its record", "transfer_id", t.ID, "status", from,
				"provider_status", v.Status)
			return nil
		default:
			// Still in progress at the provider.
			return nil
		}
	})
}

// settle moves an in-flight or paid transfer to a final status and settles
// its split item through settleItem.
func (s *Service) settle(ctx context.Context, t *Transfer, to Status, action string, settleItem func() error) error {
	if t.TransferCode == nil {
		return errors.New("transfers: the provider reported no transfer code")
	}
	if s.outcomes == nil {
		return errors.New("transfers: no payout outcomes are set")
	}
	from := t.Status
	t.Status, t.UpdatedAt = to, s.now()
	if err := s.store.move(ctx, *t, from); err != nil {
		return err
	}
	if err := settleItem(); err != nil {
		return err
	}
	s.log.InfoContext(ctx, "transfer settled", "transfer_id", t.ID, "item_id", t.ItemID, "status", to)
	return s.audit(ctx, *t, action)
}
