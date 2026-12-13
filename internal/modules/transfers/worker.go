package transfers

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

const (
	batchSize    = 20
	pollInterval = 5 * time.Second
)

// Worker sends queued transfers. Several workers, in one process or many,
// can share the queue: each transfer is claimed by one.
type Worker struct {
	s   *Service
	log *slog.Logger
}

// Run sends queued transfers until ctx is done, then returns nil.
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
			w.log.Error("transfer queue", "error", err)
		}
		wait := pollInterval
		if n == batchSize {
			wait = 0
		}
		timer.Reset(wait)
	}
}

// SendDue sends up to one batch of due transfers, oldest first, and
// returns how many it took. A transfer that errors waits; the rest go on.
func (w *Worker) SendDue(ctx context.Context) (int, error) {
	n := 0
	var errs []error
	for n < batchSize && ctx.Err() == nil {
		took, err := w.s.sendNext(ctx)
		if err != nil {
			errs = append(errs, err)
		}
		if !took {
			break
		}
		n++
	}
	return n, errors.Join(errs...)
}
