package fakes

import (
	"context"
	"sync"

	"github.com/osugodbless/paysplit/internal/contracts"
)

var _ contracts.UnitOfWork = (*UnitOfWork)(nil)

type txKey struct{}

// UnitOfWork is a contracts.UnitOfWork with no database. It follows the
// contract (nested Do joins the outer one, errors come back unchanged, a
// panic rolls back and continues) and counts outcomes so tests can assert
// that a service committed or rolled back.
type UnitOfWork struct {
	mu        sync.Mutex
	begun     int
	commits   int
	rollbacks int

	// CommitErr, if set, is returned by the outermost Do after fn succeeds,
	// as if the database refused the commit. Set it before the code under
	// test runs.
	CommitErr error
}

// Do runs fn as described by contracts.UnitOfWork.
func (u *UnitOfWork) Do(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if InTx(ctx) {
		return fn(ctx)
	}
	// A real Begin fails on a done context, before anything runs.
	if err := ctx.Err(); err != nil {
		return err
	}

	u.mu.Lock()
	u.begun++
	u.mu.Unlock()

	committed := false
	defer func() {
		if !committed {
			u.mu.Lock()
			u.rollbacks++
			u.mu.Unlock()
		}
	}()

	if err := fn(context.WithValue(ctx, txKey{}, true)); err != nil {
		return err
	}
	if u.CommitErr != nil {
		return u.CommitErr
	}

	committed = true
	u.mu.Lock()
	u.commits++
	u.mu.Unlock()
	return nil
}

// InTx reports whether ctx was handed out by a fake UnitOfWork's Do. Fake
// stores can use it to check that a call ran inside the unit of work.
func InTx(ctx context.Context) bool {
	v, _ := ctx.Value(txKey{}).(bool)
	return v
}

// Begun returns how many outermost transactions were started.
func (u *UnitOfWork) Begun() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.begun
}

// Commits returns how many outermost transactions committed.
func (u *UnitOfWork) Commits() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.commits
}

// Rollbacks returns how many outermost transactions rolled back, including
// those ended by a panic or a commit error.
func (u *UnitOfWork) Rollbacks() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.rollbacks
}
