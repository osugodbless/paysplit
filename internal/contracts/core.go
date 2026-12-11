package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// UnitOfWork runs several store calls as one database transaction, including
// calls into stores owned by different modules.
//
// Do starts a transaction and passes fn a context that carries it. fn must pass
// that context to every store call, because stores find the transaction there.
// A Do called with a context that already carries a transaction joins it
// instead of starting a new one, so the outer Do decides commit or rollback.
//
// If fn returns an error, the transaction is rolled back and Do returns that
// error unchanged, so errors.Is still matches it. If fn returns nil, Do
// commits and returns any commit error. If fn panics, the transaction is
// rolled back and the panic continues. A context that is already done makes
// Do fail before fn runs.
//
// In PostgreSQL a failed statement aborts the whole transaction: if a nested
// Do fails and fn swallows the error, the outer commit still fails. Return
// errors; do not swallow them inside a unit of work.
type UnitOfWork interface {
	Do(ctx context.Context, fn func(ctx context.Context) error) error
}

// Clock tells the time. Services take it through Deps instead of calling
// time.Now, so tests can pin and move time.
type Clock interface {
	Now() time.Time
}

// IDGenerator returns a new unique id. Services take it through Deps and
// generate ids in application code (never in the database). uuid.NewV7
// satisfies it in production; tests inject a deterministic generator.
type IDGenerator func() (uuid.UUID, error)
