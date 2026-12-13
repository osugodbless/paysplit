package transfers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	// checkLease is how long a claimed check is held before another
	// reconciler may take it, should this one stop partway.
	checkLease = 5 * time.Minute
	// notFoundGrace is how long after sending the provider may still not
	// know a transfer; after it, not found means the request never arrived.
	notFoundGrace = 10 * time.Minute
	// maxAttempts is how many times a payout is sent before its money goes
	// back to the salary account.
	maxAttempts = 3
	// reconcileBatch bounds one background pass; tickBatch one requested by
	// an admin, which must answer within the request deadline.
	reconcileBatch = 50
	tickBatch      = 5
	reconcileEvery = 30 * time.Second
)

// outcome is what one check did, for the pass summary.
type outcome int

const (
	outcomeWaiting outcome = iota
	outcomeSettled
	outcomeRetried
	outcomeReleased
	outcomeMismatch
	outcomeError
)

// Reconcile checks up to limit transfers due a check with the provider,
// oldest due first, and settles, retries or reschedules each.
func (s *Service) Reconcile(ctx context.Context, limit int) (contracts.ReconcileResponse, error) {
	out := contracts.ReconcileResponse{Mismatches: []contracts.TransferMismatch{}}
	var errs []error
	for out.Checked < limit && ctx.Err() == nil {
		now := s.now()
		t, err := s.store.claimCheck(ctx, now, now.Add(checkLease))
		if err != nil {
			errs = append(errs, err)
			break
		}
		if t == nil {
			break
		}
		out.Checked++
		o, m, err := s.check1(ctx, *t)
		if err != nil {
			errs = append(errs, fmt.Errorf("check transfer %s: %w", t.ID, err))
		}
		switch o {
		case outcomeSettled:
			out.Settled++
		case outcomeWaiting:
			out.Waiting++
		case outcomeRetried:
			out.Retried++
		case outcomeReleased:
			out.Released++
		case outcomeMismatch:
			out.Mismatches = append(out.Mismatches, *m)
		case outcomeError:
			out.Errors++
		}
	}
	return out, errors.Join(errs...)
}

// check1 verifies one claimed transfer with the provider and acts on the
// answer. A transfer is only ever sent again after the provider has said
// it doesn't have it.
func (s *Service) check1(ctx context.Context, t Transfer) (outcome, *contracts.TransferMismatch, error) {
	v, err := s.verifier.VerifyTransfer(ctx, t.Reference)
	switch {
	case errors.Is(err, contracts.ErrTransferNotFound):
		return s.notFound(ctx, t)
	case err == nil && v.Reference != t.Reference:
		err = errors.New("the provider answered for another reference")
	}
	if err != nil {
		s.log.WarnContext(ctx, "transfer check failed", "transfer_id", t.ID, "error", err)
		return outcomeError, nil, s.store.reschedule(ctx, t.ID, s.now().Add(checkBackoff(t.CheckAttempts)), errorText(err))
	}
	res, m, err := s.apply(ctx, t.Reference, v)
	if err != nil {
		return outcomeError, nil, err
	}
	switch res {
	case resultSettled, resultUnchanged:
		return outcomeSettled, nil, nil
	case resultMismatch:
		// Left for a person to look at; checked again much later.
		return outcomeMismatch, m, s.store.reschedule(ctx, t.ID, s.now().Add(time.Hour), nil)
	default:
		return outcomeWaiting, nil, nil
	}
}

// notFound handles a transfer the provider has no record of. Soon after
// sending that may only be delay, so it waits; later it means the request
// never arrived, so the attempt is closed and the payout sent again under
// a new reference, or, after maxAttempts, its money returned.
func (s *Service) notFound(ctx context.Context, t Transfer) (outcome, *contracts.TransferMismatch, error) {
	now := s.now()
	if t.SentAt == nil {
		return outcomeError, nil, fmt.Errorf("transfer %s is %s but was never sent", t.ID, t.Status)
	}
	if now.Sub(*t.SentAt) < notFoundGrace {
		return outcomeWaiting, nil, s.store.reschedule(ctx, t.ID, t.SentAt.Add(notFoundGrace), nil)
	}
	var o outcome
	var mm *contracts.TransferMismatch
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		cur, err := s.store.byReference(ctx, t.Reference, true)
		if err != nil {
			return err
		}
		switch cur.Status {
		case StatusSending, StatusUnknown:
		case StatusSubmitted:
			// The provider accepted it, yet has no record of it.
			o, mm = outcomeMismatch, &contracts.TransferMismatch{TransferID: cur.ID, Kind: mismatchStatus,
				LocalStatus: string(cur.Status), ProviderStatus: "not_found", LocalAmount: cur.Amount}
			if err := s.report(ctx, *mm); err != nil {
				return err
			}
			return s.store.reschedule(ctx, cur.ID, now.Add(time.Hour), nil)
		default:
			o = outcomeSettled
			return nil
		}
		from := cur.Status
		reason := contracts.PayoutNotSent
		cur.Status, cur.FailureReason, cur.NextCheckAt, cur.UpdatedAt = StatusFailed, &reason, nil, now
		cur.LastError = new("the provider has no transfer with this reference")
		if err := s.store.move(ctx, *cur, from); err != nil {
			return err
		}
		if err := s.audit(ctx, *cur, "transfer.not_sent"); err != nil {
			return err
		}
		if cur.Attempt >= maxAttempts {
			o = outcomeReleased
			if s.outcomes == nil {
				return errors.New("transfers: no payout outcomes are set")
			}
			s.log.WarnContext(ctx, "transfer never sent, payout returned", "transfer_id", cur.ID, "item_id", cur.ItemID,
				"attempts", cur.Attempt)
			if err := s.outcomes.PayoutFailed(ctx, cur.ItemID, contracts.PayoutNotSent); err != nil {
				return err
			}
			return s.progress(ctx, *cur, contracts.TransactionFailed, "")
		}
		o = outcomeRetried
		id, err := s.ids()
		if err != nil {
			return fmt.Errorf("transfer id: %w", err)
		}
		next := Transfer{ID: id, UserID: cur.UserID, RunID: cur.RunID, ItemID: cur.ItemID, BeneficiaryID: cur.BeneficiaryID,
			RecipientCode: cur.RecipientCode, Amount: cur.Amount, Reason: cur.Reason, Reference: id.String(), CreatedAt: now}
		added, err := s.store.insertQueued(ctx, next, now.Add(retryBackoff(cur.Attempt)))
		if err != nil {
			return err
		}
		if !added {
			return fmt.Errorf("transfer %s: the item already has a live transfer", cur.ID)
		}
		s.log.InfoContext(ctx, "transfer never sent, retrying", "transfer_id", cur.ID, "item_id", cur.ItemID,
			"next_attempt", cur.Attempt+1)
		if err := s.progress(ctx, next, contracts.TransactionRetrying, next.Reference); err != nil {
			return err
		}
		return s.noticeRetry(ctx, next.UserID, cur.ItemID, cur.Amount, cur.Attempt+1)
	})
	if err != nil {
		return outcomeError, nil, err
	}
	return o, mm, nil
}

// retryBackoff is how long a payout waits before attempt+1: a minute, then
// doubling.
func retryBackoff(attempt int) time.Duration {
	return time.Minute << min(attempt-1, 6)
}

// Reconciler checks uncertain transfers in the background.
type Reconciler struct {
	s   *Service
	log *slog.Logger
}

// Run reconciles due transfers until ctx is done, then returns nil.
func (r *Reconciler) Run(ctx context.Context) error {
	ticker := time.NewTicker(reconcileEvery)
	defer ticker.Stop()
	for {
		out, err := r.s.Reconcile(ctx, reconcileBatch)
		if err != nil && ctx.Err() == nil {
			r.log.Error("transfer reconciler", "error", err)
		}
		if out.Checked > 0 {
			r.log.Info("transfers reconciled", "checked", out.Checked, "settled", out.Settled, "waiting", out.Waiting,
				"retried", out.Retried, "released", out.Released, "errors", out.Errors, "mismatches", len(out.Mismatches))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// noticeRetry tells the user a payout is being sent again, once per attempt.
func (s *Service) noticeRetry(ctx context.Context, userID, itemID uuid.UUID, amount int64, attempt int) error {
	if err := s.notifier.Notify(ctx, contracts.Notification{UserID: userID, Type: contracts.NotifyTransferRetrying,
		EventKey: itemID.String() + ":" + strconv.Itoa(attempt), Data: map[string]string{
			"amount_kobo": strconv.FormatInt(amount, 10), "attempt": strconv.Itoa(attempt),
			"max_attempts": strconv.Itoa(maxAttempts)}}); err != nil {
		return fmt.Errorf("notify transfer retrying: %w", err)
	}
	return nil
}
