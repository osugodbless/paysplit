package reconciliation

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// tick is how often the worker checks whether the daily run is due.
const tick = 10 * time.Minute

// Worker starts the scheduled run once it is due. Several workers can
// share the database: only one run happens at a time.
type Worker struct {
	s     *Service
	log   *slog.Logger
	every time.Duration
}

// Run checks every tick until ctx is done, then returns nil.
func (w *Worker) Run(ctx context.Context) error {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		if _, err := w.RunDue(ctx); err != nil && ctx.Err() == nil {
			w.log.Error("scheduled reconciliation", "error", err)
		}
		timer.Reset(w.every)
	}
}

// RunDue starts the scheduled run if it is due and reports whether it
// ran. Another run in progress means it isn't.
func (w *Worker) RunDue(ctx context.Context) (bool, error) {
	due, err := w.s.store.due(ctx, w.s.now(), interval, retryAfter)
	if err != nil || !due {
		return false, err
	}
	_, err = w.s.Run(ctx, triggerScheduled, nil)
	if errors.Is(err, contracts.ErrReconciliationRunning) {
		return false, nil
	}
	return err == nil, err
}
