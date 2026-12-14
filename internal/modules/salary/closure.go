package salary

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
	deactivateEvery = time.Minute
	deactivateBatch = 20
	// deactivateLease covers one provider call and its record.
	deactivateLease = 2 * time.Minute
	// deactivateMaxWait caps the wait between failed tries.
	deactivateMaxWait = time.Hour
	// deactivationRefused is kept when the provider refuses for good; a
	// person has to look at it.
	deactivationRefused = "The provider refused to deactivate the account."
)

// OnAccountClosed closes the user's salary account under its lock, so a
// pay-in either lands before, and blocks the closure as unsplit salary, or
// after, on a closed account. An account the provider opened is queued for
// deactivation once the closure commits.
func (s *Service) OnAccountClosed(ctx context.Context, c contracts.AccountClosure) error {
	if err := s.store.lockUser(ctx, c.UserID); err != nil {
		return err
	}
	a, err := s.store.get(ctx, c.UserID)
	if err != nil {
		return err
	}
	if a.Status == contracts.SalaryAccountNotStarted || a.Status == contracts.SalaryAccountClosed {
		return nil
	}
	at := c.At.UTC().Truncate(time.Microsecond)
	a.Status, a.ClosedAt, a.UpdatedAt = contracts.SalaryAccountClosed, &at, at
	if a.ProviderID != nil {
		a.NextDeactivationAt = &at
	}
	if err := s.store.save(ctx, a); err != nil {
		return err
	}
	return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: c.ActorType, ActorID: c.ActorID,
		Action: "salary_account.closed", EntityType: "salary_account", EntityID: c.UserID})
}

// ClosureBlockers reports salary no split has taken yet.
func (s *Service) ClosureBlockers(ctx context.Context, userID uuid.UUID) ([]contracts.ClosureBlocker, error) {
	n, err := s.store.unsplitCount(ctx, userID)
	if err != nil || n == 0 {
		return nil, err
	}
	msg := "1 salary payment hasn't been split yet."
	if n > 1 {
		msg = strconv.Itoa(n) + " salary payments haven't been split yet."
	}
	return []contracts.ClosureBlocker{{Code: contracts.BlockerSalaryUnsplit, Message: msg}}, nil
}

// Deactivate deactivates up to limit closed accounts at the provider and
// returns how many it finished. A provider error is retried later, waiting
// longer each time; a refusal is kept for a person to look at.
func (s *Service) Deactivate(ctx context.Context, limit int) (int, error) {
	due, err := s.store.claimDeactivations(ctx, s.now(), deactivateLease, limit)
	if err != nil {
		return 0, fmt.Errorf("salary: %w", err)
	}
	done := 0
	for _, d := range due {
		perr := s.closer.DeactivateDedicatedAccount(ctx, d.ProviderID)
		if err := s.recordDeactivation(context.WithoutCancel(ctx), d, perr); err != nil {
			return done, fmt.Errorf("salary: %w", err)
		}
		if perr == nil {
			done++
		} else {
			s.log.Error("deactivate salary account", "user_id", d.UserID, "error", perr)
		}
	}
	return done, nil
}

func (s *Service) recordDeactivation(ctx context.Context, d deactivation, perr error) error {
	ctx, cancel := context.WithTimeout(ctx, recordTimeout)
	defer cancel()
	return s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.lockUser(ctx, d.UserID); err != nil {
			return err
		}
		a, err := s.store.get(ctx, d.UserID)
		if err != nil {
			return err
		}
		if a.ProviderID == nil || *a.ProviderID != d.ProviderID || a.DeactivatedAt != nil {
			return nil
		}
		now := s.now()
		if a.Status != contracts.SalaryAccountClosed {
			// Reopened while the provider was deactivating it. If the bank
			// account is gone, it has to be opened again; if the provider
			// failed, the account is still there and nothing changes.
			deactivated := perr == nil
			if !deactivated || a.Status != contracts.SalaryAccountActive {
				return nil
			}
			a.Status, a.Reason, a.UpdatedAt = contracts.SalaryAccountFailed, reasonReopened, now
			if err := s.store.save(ctx, a); err != nil {
				return err
			}
			return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: contracts.ActorSystem, ActorID: uuid.Nil,
				Action: "salary_account.deactivated", EntityType: "salary_account", EntityID: d.UserID,
				Metadata: map[string]string{"reopened": "true"}})
		}
		a.DeactivationAttempts++
		a.UpdatedAt = now
		var action string
		switch {
		case perr == nil:
			a.DeactivatedAt, a.NextDeactivationAt = &now, nil
			action = "salary_account.deactivated"
		case errors.Is(perr, contracts.ErrInvalidInput):
			a.DeactivationError, a.NextDeactivationAt = deactivationRefused, nil
			action = "salary_account.deactivation_refused"
		default:
			next := now.Add(deactivationWait(a.DeactivationAttempts))
			a.NextDeactivationAt = &next
		}
		if err := s.store.save(ctx, a); err != nil || action == "" {
			return err
		}
		return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: contracts.ActorSystem, ActorID: uuid.Nil,
			Action: action, EntityType: "salary_account", EntityID: d.UserID,
			Metadata: map[string]string{"attempt": strconv.Itoa(a.DeactivationAttempts)}})
	})
}

// deactivationWait doubles from a minute after each failed try, up to an
// hour.
func deactivationWait(attempts int) time.Duration {
	wait := time.Minute
	for i := 1; i < attempts && wait < deactivateMaxWait; i++ {
		wait *= 2
	}
	return min(wait, deactivateMaxWait)
}

// Deactivator deactivates closed salary accounts in the background.
type Deactivator struct {
	s   *Service
	log *slog.Logger
}

// Run deactivates what is due now and then every minute, until ctx ends.
func (d *Deactivator) Run(ctx context.Context) error {
	ticker := time.NewTicker(deactivateEvery)
	defer ticker.Stop()
	for {
		d.round(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// round works through full batches until one comes back short or fails.
func (d *Deactivator) round(ctx context.Context) {
	for {
		n, err := d.s.Deactivate(ctx, deactivateBatch)
		if err != nil {
			if ctx.Err() == nil {
				d.log.Error("deactivate salary accounts", "error", err)
			}
			return
		}
		if n > 0 {
			d.log.Info("salary accounts deactivated", "count", n)
		}
		if n < deactivateBatch || ctx.Err() != nil {
			return
		}
	}
}

// OnAccountReopened reopens the salary account under its lock. One the
// provider hasn't deactivated yet comes back as it was; otherwise it waits,
// failed, to be opened again, keeping its ledger account and the money in
// it.
func (s *Service) OnAccountReopened(ctx context.Context, c contracts.AccountClosure) error {
	if err := s.store.lockUser(ctx, c.UserID); err != nil {
		return err
	}
	a, err := s.store.get(ctx, c.UserID)
	if err != nil {
		return err
	}
	if a.Status != contracts.SalaryAccountClosed {
		return nil
	}
	stillOpen := a.ProviderID != nil && a.LedgerID != nil && a.DeactivatedAt == nil && a.DeactivationError == ""
	if stillOpen {
		a.Status, a.Reason = contracts.SalaryAccountActive, ""
	} else {
		a.Status, a.Reason = contracts.SalaryAccountFailed, reasonReopened
	}
	a.ClosedAt, a.DeactivatedAt, a.NextDeactivationAt = nil, nil, nil
	a.DeactivationError, a.DeactivationAttempts = "", 0
	a.UpdatedAt = c.At.UTC().Truncate(time.Microsecond)
	if err := s.store.save(ctx, a); err != nil {
		return err
	}
	return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: c.ActorType, ActorID: c.ActorID,
		Action: "salary_account.reopened", EntityType: "salary_account", EntityID: c.UserID,
		Metadata: map[string]string{"status": string(a.Status)}})
}
