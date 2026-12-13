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
	// sendTimeout bounds one call to the provider.
	sendTimeout = 30 * time.Second
	// recordTimeout bounds saving the provider's answer, even during shutdown.
	recordTimeout = 10 * time.Second
	maxErrorLen   = 500
	// retryDelay is how long a transfer waits after a check that errored,
	// so one stuck transfer can't hold up the queue.
	retryDelay = time.Minute
	// sendingCheck gives the worker time to record the provider's answer
	// before a sending transfer is checked.
	sendingCheck = 2 * time.Minute
	// submittedCheck gives the provider's outcome event time to arrive.
	submittedCheck = 10 * time.Minute
	// unknownCheck is how soon a transfer with no clear answer is checked.
	unknownCheck = time.Minute
)

// lagos is Nigeria's time zone, which has no daylight saving: daily limits
// reset at midnight there.
var lagos = time.FixedZone("WAT", 60*60)

type Service struct {
	store       *store
	uow         contracts.UnitOfWork
	sender      contracts.TransferSender
	verifier    contracts.TransferVerifier
	eligibility contracts.Eligibility
	outcomes    contracts.PayoutOutcomes
	auditor     contracts.Auditor
	notifier    contracts.Notifier
	history     contracts.TransactionRecorder
	clock       contracts.Clock
	ids         contracts.IDGenerator
	log         *slog.Logger
}

// Queue adds a transfer for a split item's held money, in the caller's
// unit of work. An item that already has a live transfer keeps it.
func (s *Service) Queue(ctx context.Context, in contracts.PayoutRequest) error {
	if in.Amount <= 0 || in.RecipientCode == "" || in.ItemID == uuid.Nil || in.UserID == uuid.Nil {
		return fmt.Errorf("queue transfer: %w: incomplete payout request", contracts.ErrInvalidInput)
	}
	id, err := s.ids()
	if err != nil {
		return fmt.Errorf("transfer id: %w", err)
	}
	now := s.now()
	added, err := s.store.insertQueued(ctx, Transfer{ID: id, UserID: in.UserID, RunID: in.RunID, ItemID: in.ItemID,
		BeneficiaryID: in.BeneficiaryID, RecipientCode: in.RecipientCode, Amount: in.Amount, Reason: in.Reason,
		Reference: id.String(), CreatedAt: now}, now)
	if err != nil || !added {
		return err
	}
	dest, run := in.BeneficiaryID, in.RunID
	if err := s.history.Record(ctx, contracts.HistoryEntry{UserID: in.UserID, Source: contracts.SourceSplitItem,
		SourceID: in.ItemID, Type: contracts.TransactionBeneficiaryTransfer, Status: contracts.TransactionPending,
		Amount: in.Amount, Reference: id.String(), Description: "Transfer to " + in.BeneficiaryName, Category: in.Category,
		SourceName: "Salary account", DestinationType: contracts.DestinationBeneficiary, DestinationID: &dest,
		DestinationName: in.BeneficiaryName, OccurredAt: now, SplitRunID: &run, RuleName: in.RuleName}); err != nil {
		return fmt.Errorf("record transfer: %w", err)
	}
	return nil
}

// progress updates the item's history row. Its outcome is set by the
// split, which settles the item; transfers adds what only it knows.
func (s *Service) progress(ctx context.Context, t Transfer, u contracts.HistoryUpdate) error {
	u.Source, u.SourceID = contracts.SourceSplitItem, t.ItemID
	if err := s.history.Progress(ctx, u); err != nil {
		return fmt.Errorf("transfer history: %w", err)
	}
	return nil
}

// sendNext sends the oldest queued transfer. It reports false when none
// was queued.
func (s *Service) sendNext(ctx context.Context) (bool, error) {
	var t *Transfer
	send := false
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		var err error
		if t, err = s.store.claimQueued(ctx, s.now()); err != nil || t == nil {
			return err
		}
		if err := s.store.lockUser(ctx, t.UserID); err != nil {
			return err
		}
		reason, err := s.check(ctx, *t)
		if err != nil {
			return err
		}
		if reason != "" {
			return s.fail(ctx, t, StatusQueued, reason, nil)
		}
		now := s.now()
		check := now.Add(sendingCheck)
		t.Status, t.SentAt, t.NextCheckAt, t.UpdatedAt = StatusSending, &now, &check, now
		send = true
		return s.store.move(ctx, *t, StatusQueued)
	})
	if err != nil && t != nil {
		now := s.now()
		if perr := s.store.postpone(ctx, t.ID, now, now.Add(retryDelay), errorText(err)); perr != nil {
			err = errors.Join(err, perr)
		}
		return true, fmt.Errorf("transfer %s: %w", t.ID, err)
	}
	if err != nil || t == nil || !send {
		return t != nil, err
	}

	callCtx, cancel := context.WithTimeout(ctx, sendTimeout)
	res, sendErr := s.sender.InitiateTransfer(callCtx, contracts.TransferInput{Reference: t.Reference,
		RecipientCode: t.RecipientCode, Amount: t.Amount, Reason: t.Reason})
	cancel()

	// The answer is saved even when ctx ends: a sent transfer must not be
	// forgotten. If saving fails it stays sending, for verification.
	recCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	return true, s.uow.Do(recCtx, func(ctx context.Context) error {
		now := s.now()
		t.UpdatedAt = now
		switch {
		case sendErr == nil:
			check := now.Add(submittedCheck)
			t.Status, t.TransferCode, t.NextCheckAt = StatusSubmitted, &res.TransferCode, &check
			if err := s.store.move(ctx, *t, StatusSending); err != nil {
				return err
			}
			if err := s.progress(ctx, *t, contracts.HistoryUpdate{ProviderReference: res.TransferCode}); err != nil {
				return err
			}
			s.log.InfoContext(ctx, "transfer submitted", "transfer_id", t.ID, "item_id", t.ItemID, "status", res.Status)
			return s.audit(ctx, *t, "transfer.submitted")
		case errors.Is(sendErr, contracts.ErrTransferRejected):
			return s.fail(ctx, t, StatusSending, contracts.PayoutRejected, sendErr)
		default:
			check := now.Add(unknownCheck)
			t.Status, t.LastError, t.NextCheckAt = StatusUnknown, errorText(sendErr), &check
			s.log.WarnContext(ctx, "transfer outcome unknown", "transfer_id", t.ID, "item_id", t.ItemID, "error", sendErr)
			return s.store.move(ctx, *t, StatusSending)
		}
	})
}

// check returns why the user may not send t now, or "".
func (s *Service) check(ctx context.Context, t Transfer) (contracts.PayoutFailure, error) {
	el, err := s.eligibility.Eligibility(ctx, t.UserID)
	if err != nil {
		return "", fmt.Errorf("transfer eligibility: %w", err)
	}
	switch {
	case !el.CanUseFinancialActions:
		return contracts.PayoutKYCRequired, nil
	case t.Amount > el.PerTransactionLimit:
		return contracts.PayoutTransactionLimit, nil
	}
	sent, err := s.store.sentSince(ctx, t.UserID, dayStart(s.clock.Now()))
	if err != nil {
		return "", err
	}
	if sent+t.Amount > el.DailyLimit {
		return contracts.PayoutDailyLimit, nil
	}
	return "", nil
}

// fail records that t was not sent and returns its money to the salary
// account through the split it came from.
func (s *Service) fail(ctx context.Context, t *Transfer, from Status, reason contracts.PayoutFailure, cause error) error {
	t.Status, t.FailureReason, t.NextCheckAt, t.UpdatedAt = StatusFailed, &reason, nil, s.now()
	if cause != nil {
		t.LastError = errorText(cause)
	}
	if err := s.store.move(ctx, *t, from); err != nil {
		return err
	}
	if s.outcomes == nil {
		return errors.New("transfers: no payout outcomes are set")
	}
	if err := s.outcomes.PayoutFailed(ctx, t.ItemID, reason); err != nil {
		return err
	}
	if t.TransferCode != nil {
		if err := s.progress(ctx, *t, contracts.HistoryUpdate{ProviderReference: *t.TransferCode}); err != nil {
			return err
		}
	}

	s.log.InfoContext(ctx, "transfer failed", "transfer_id", t.ID, "item_id", t.ItemID, "reason", reason)
	return s.audit(ctx, *t, "transfer.failed")
}

func (s *Service) audit(ctx context.Context, t Transfer, action string) error {
	md := map[string]string{"user_id": t.UserID.String(), "run_id": t.RunID.String(), "item_id": t.ItemID.String(),
		"beneficiary_id": t.BeneficiaryID.String(), "amount": strconv.FormatInt(t.Amount, 10), "reference": t.Reference,
		"attempt": strconv.Itoa(t.Attempt)}
	if t.FailureReason != nil {
		md["reason"] = string(*t.FailureReason)
	}
	return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: contracts.ActorSystem, Action: action,
		EntityType: "transfer", EntityID: t.ID, Metadata: md})
}

// dayStart is midnight in Lagos on the day of now.
func dayStart(now time.Time) time.Time {
	y, m, d := now.In(lagos).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, lagos)
}

func errorText(err error) *string {
	s := err.Error()
	if len(s) > maxErrorLen {
		s = s[:maxErrorLen]
	}
	return &s
}

func (s *Service) now() time.Time { return s.clock.Now().UTC().Truncate(time.Microsecond) }
