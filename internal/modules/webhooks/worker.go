package webhooks

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	batchSize     = 20
	pollInterval  = 5 * time.Second
	handleTimeout = 30 * time.Second
	// lease must outlast handleTimeout, or a slow handler could be claimed twice.
	lease        = 2 * time.Minute
	maxAttempts  = 10
	firstBackoff = 30 * time.Second
	maxBackoff   = time.Hour
	maxErrorLen  = 500
)

// Worker processes stored events. Run it in one goroutine per process;
// several processes can share the queue.
type Worker struct {
	s   *Service
	log *slog.Logger
}

// Run processes due events until ctx is done, then returns nil. A new
// event wakes it at once; otherwise it polls.
func (w *Worker) Run(ctx context.Context) error {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		case <-w.s.wake:
		}
		n, err := w.ProcessDue(ctx)
		if err != nil && ctx.Err() == nil {
			w.log.Error("webhook queue", "error", err)
		}
		wait := pollInterval
		if n == batchSize {
			wait = 0
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(wait)
	}
}

// ProcessDue claims one batch of due events, oldest first, and dispatches
// each to its handler. It returns how many it claimed.
func (w *Worker) ProcessDue(ctx context.Context) (int, error) {
	now := w.s.clock.Now().UTC()
	batch, err := w.s.store.claimDue(ctx, now, now.Add(lease), batchSize)
	if err != nil {
		return 0, err
	}
	var errs []error
	for _, e := range batch {
		errs = append(errs, w.process(ctx, e))
	}
	return len(batch), errors.Join(errs...)
}

func (w *Worker) process(ctx context.Context, e contracts.WebhookEvent) error {
	h, ok := w.s.handlers[e.Provider+"/"+e.Type]
	if !ok {
		w.log.Info("webhook ignored: no handler", "event_id", e.ID, "event_type", e.Type)
		return w.s.store.finish(ctx, e.ID, "ignored", w.s.now(), nil)
	}
	err := w.handle(ctx, h, e)
	now := w.s.now()
	switch {
	case err == nil:
		w.log.Info("webhook processed", "event_id", e.ID, "event_type", e.Type, "attempt", e.Attempt)
		return w.s.store.finish(ctx, e.ID, "processed", now, nil)
	case contracts.KindOf(err) != nil || e.Attempt >= maxAttempts:
		w.log.Warn("webhook failed", "event_id", e.ID, "event_type", e.Type, "attempt", e.Attempt, "error", err)
		reason := errorText(err)
		return w.s.store.finish(ctx, e.ID, "failed", now, &reason)
	default:
		w.log.Warn("webhook will retry", "event_id", e.ID, "event_type", e.Type, "attempt", e.Attempt, "error", err)
		return w.s.store.reschedule(ctx, e.ID, now.Add(backoff(e.Attempt)), errorText(err))
	}
}

// handle runs a handler with a timeout and turns a panic into an error, so
// one bad event can't stop the worker.
func (w *Worker) handle(ctx context.Context, h contracts.WebhookHandler, e contracts.WebhookEvent) (err error) {
	ctx, cancel := context.WithTimeout(ctx, handleTimeout)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			err = errors.New("webhook handler panicked")
			w.log.Error("webhook handler panicked", "event_id", e.ID, "panic", r)
		}
	}()
	return h.HandleWebhook(ctx, e)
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
