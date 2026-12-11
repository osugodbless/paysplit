package database

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/osugodbless/paysplit/internal/contracts"
)

var _ contracts.UnitOfWork = (*UnitOfWork)(nil)

// rollbackTimeout bounds a rollback that runs after ctx was cancelled.
const rollbackTimeout = 5 * time.Second

// Beginner starts transactions. *pgxpool.Pool satisfies it.
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// UnitOfWork is the PostgreSQL contracts.UnitOfWork: Do runs fn in one
// transaction, carried in the context it passes to fn.
type UnitOfWork struct {
	db Beginner
}

// NewUnitOfWork returns a UnitOfWork that begins transactions on db.
func NewUnitOfWork(db Beginner) *UnitOfWork {
	return &UnitOfWork{db: db}
}

// Do implements contracts.UnitOfWork. A Do inside another Do joins the outer
// transaction. fn's error is returned unchanged; commit and begin errors are
// wrapped. A panic in fn rolls back and continues.
func (u *UnitOfWork) Do(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := ctx.Value(txKey{}).(pgx.Tx); ok {
		return fn(ctx)
	}

	tx, err := u.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		// Roll back even if ctx is already cancelled, but not forever.
		rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
		defer cancel()
		_ = tx.Rollback(rbCtx) // the original error (or panic) is what matters
	}()

	if err := fn(context.WithValue(ctx, txKey{}, tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	committed = true
	return nil
}
