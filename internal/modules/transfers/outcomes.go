package transfers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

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
	res, m, err := s.apply(ctx, ref, v)
	if err != nil {
		return err
	}
	if res == resultMismatch && m.Kind == mismatchAmount {
		return fmt.Errorf("transfer outcome: %w: the provider reports %d kobo, not %d", contracts.ErrConflict, v.Amount, m.LocalAmount)
	}
	return nil
}

// result is what applying the provider's status did to a transfer.
type result int

const (
	// Still in progress at the provider; checked again later.
	resultWaiting result = iota
	// Moved to a final status, with its split item settled.
	resultSettled
	// Already where the provider says.
	resultUnchanged
	// The provider disagrees; recorded and left alone.
	resultMismatch
)

const (
	mismatchAmount = "amount"
	mismatchStatus = "status"
)

// apply moves the transfer to the provider's status and settles its split
// item. A transfer only moves forward: success, then possibly reversal; a
// failure or reversal is final. A provider amount or status that disagrees
// with the record is reported as a mismatch and changes nothing.
func (s *Service) apply(ctx context.Context, ref string, v contracts.TransferResult) (result, *contracts.TransferMismatch, error) {
	var res result
	var mm *contracts.TransferMismatch
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		t, err := s.store.byReference(ctx, ref, true)
		if err != nil {
			return err
		}
		if t == nil {
			return fmt.Errorf("transfer %s vanished", ref)
		}
		if v.Amount != t.Amount {
			res, mm = resultMismatch, &contracts.TransferMismatch{TransferID: t.ID, Kind: mismatchAmount,
				LocalStatus: string(t.Status), ProviderStatus: v.Status, LocalAmount: t.Amount, ProviderAmount: &v.Amount}
			return s.report(ctx, *mm)
		}
		if v.TransferCode != "" {
			t.TransferCode = &v.TransferCode
		}
		from := t.Status
		inFlight := from == StatusSending || from == StatusSubmitted || from == StatusUnknown
		final := v.Status == contracts.TransferSucceeded || v.Status == contracts.TransferFailed || v.Status == contracts.TransferReversed
		res = resultSettled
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
			res = resultUnchanged
			return nil
		case final:
			res, mm = resultMismatch, &contracts.TransferMismatch{TransferID: t.ID, Kind: mismatchStatus,
				LocalStatus: string(from), ProviderStatus: v.Status, LocalAmount: t.Amount, ProviderAmount: &v.Amount}
			return s.report(ctx, *mm)
		case !inFlight:
			res = resultUnchanged
			return nil
		default:
			// Still in progress at the provider: it has the transfer, so a
			// sending or unknown one is submitted. Check again later.
			res = resultWaiting
			check := s.now().Add(checkBackoff(t.CheckAttempts))
			t.NextCheckAt, t.UpdatedAt = &check, s.now()
			if t.TransferCode != nil {
				t.Status = StatusSubmitted
			}
			return s.store.move(ctx, *t, from)
		}
	})
	if err != nil {
		return 0, nil, err
	}
	return res, mm, nil
}

// report records a mismatch, logging it the first time it is seen.
func (s *Service) report(ctx context.Context, m contracts.TransferMismatch) error {
	id, err := s.ids()
	if err != nil {
		return fmt.Errorf("mismatch id: %w", err)
	}
	fresh, err := s.store.insertMismatch(ctx, id, m, s.now())
	if err != nil {
		return err
	}
	if fresh {
		s.log.ErrorContext(ctx, "transfer differs at the provider", "transfer_id", m.TransferID, "kind", m.Kind,
			"status", m.LocalStatus, "provider_status", m.ProviderStatus, "amount", m.LocalAmount)
	}
	return nil
}

// checkBackoff doubles from a minute after each check, up to an hour.
func checkBackoff(checks int) time.Duration {
	d := time.Minute
	for i := 1; i < checks && d < time.Hour; i++ {
		d *= 2
	}
	return min(d, time.Hour)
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
	t.Status, t.NextCheckAt, t.UpdatedAt = to, nil, s.now()
	if err := s.store.move(ctx, *t, from); err != nil {
		return err
	}
	if err := settleItem(); err != nil {
		return err
	}
	if err := s.progress(ctx, *t, settledStatus[to], ""); err != nil {
		return err
	}
	s.log.InfoContext(ctx, "transfer settled", "transfer_id", t.ID, "item_id", t.ItemID, "status", to)
	return s.audit(ctx, *t, action)
}

var settledStatus = map[Status]contracts.TransactionStatus{StatusSuccessful: contracts.TransactionSuccessful,
	StatusReversed: contracts.TransactionReversed}
