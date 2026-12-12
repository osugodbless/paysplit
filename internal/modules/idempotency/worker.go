package idempotency

import (
	"context"
	"log/slog"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	purgeInterval = 10 * time.Minute
	purgeBatch    = 1000
)

// Worker deletes expired keys.
type Worker struct {
	store keyStore
	clock contracts.Clock
	log   *slog.Logger
}

// Run purges until ctx is done.
func (w *Worker) Run(ctx context.Context) error {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		n, err := w.store.purge(ctx, w.clock.Now().UTC(), purgeBatch)
		if err != nil && ctx.Err() == nil {
			w.log.Error("purge idempotency keys", "error", err)
		}
		wait := purgeInterval
		if n == purgeBatch {
			wait = 0
		}
		timer.Reset(wait)
	}
}
