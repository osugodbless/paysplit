package database

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Querier runs SQL. *pgxpool.Pool and pgx.Tx both satisfy it, so a store
// runs the same code inside and outside a unit of work.
type Querier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// txKey is the context key under which UnitOfWork.Do stores its transaction.
type txKey struct{}

// FromContext returns the transaction that UnitOfWork.Do put in ctx, or
// fallback (normally the pool) when ctx carries none. Stores call it on
// every query:
//
//	q := database.FromContext(ctx, s.pool)
//	err := q.QueryRow(ctx, query, id).Scan(&row.ID)
func FromContext(ctx context.Context, fallback Querier) Querier {
	if tx, ok := ctx.Value(txKey{}).(pgx.Tx); ok {
		return tx
	}
	return fallback
}
