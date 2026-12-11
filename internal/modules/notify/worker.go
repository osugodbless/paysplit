package notify

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	batchSize    = 20
	pollInterval = 5 * time.Second
	sendTimeout  = 30 * time.Second
	// lease must outlast sendTimeout, or a slow send could be claimed twice.
	lease        = 2 * time.Minute
	maxAttempts  = 8
	firstBackoff = 30 * time.Second
	maxBackoff   = time.Hour
	maxErrorLen  = 500
)

// Worker sends queued emails. Run it in one goroutine per process; several
// processes can share the outbox.
type Worker struct {
	store  *store
	users  contracts.UserDirectory
	mailer contracts.Mailer
	clock  contracts.Clock
	log    *slog.Logger
}

// Run sends due emails until ctx is done, then returns nil.
func (w *Worker) Run(ctx context.Context) error {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		n, err := w.SendDue(ctx)
		if err != nil && ctx.Err() == nil {
			w.log.Error("email outbox", "error", err)
		}
		wait := pollInterval
		if n == batchSize {
			wait = 0 // more may be due
		}
		timer.Reset(wait)
	}
}

// SendDue claims one batch of due emails and sends them, returning how many
// it claimed.
func (w *Worker) SendDue(ctx context.Context) (int, error) {
	now := w.clock.Now().UTC()
	batch, err := w.store.claimDue(ctx, now, now.Add(lease), batchSize)
	if err != nil {
		return 0, err
	}
	var errs []error
	for _, c := range batch {
		errs = append(errs, w.send(ctx, c))
	}
	return len(batch), errors.Join(errs...)
}

func (w *Worker) send(ctx context.Context, c claimed) error {
	err := w.deliver(ctx, c)
	now := w.clock.Now().UTC()
	switch {
	case err == nil:
		w.log.Info("email sent", "outbox_id", c.ID)
		return w.store.markSent(ctx, c.ID, now)
	case permanent(err) || c.Attempts >= maxAttempts:
		w.log.Warn("email failed", "outbox_id", c.ID, "attempts", c.Attempts, "error", err)
		return w.store.markFailed(ctx, c.ID, errorText(err))
	default:
		return w.store.reschedule(ctx, c.ID, now.Add(backoff(c.Attempts)), errorText(err))
	}
}

func (w *Worker) deliver(ctx context.Context, c claimed) error {
	to, err := w.users.ContactEmail(ctx, c.UserID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	return w.mailer.Send(ctx, contracts.Email{
		To: to, Subject: c.Title, Text: c.Body, IdempotencyKey: c.ID.String(),
	})
}

// permanent errors will fail again however often they are retried.
func permanent(err error) bool {
	return errors.Is(err, contracts.ErrInvalidInput) || errors.Is(err, contracts.ErrNotFound)
}

// backoff doubles from firstBackoff after each failed attempt, up to
// maxBackoff: 30s, 1m, 2m, 4m, ...
func backoff(attempts int) time.Duration {
	d := firstBackoff
	for i := 1; i < attempts && d < maxBackoff; i++ {
		d *= 2
	}
	return min(d, maxBackoff)
}

func errorText(err error) string {
	s := err.Error()
	if len(s) > maxErrorLen {
		s = s[:maxErrorLen]
	}
	return s
}
