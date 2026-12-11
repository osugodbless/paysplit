// Package database holds the PostgreSQL plumbing shared by every module: the
// connection pool, the unit of work, the Querier stores run SQL through, and
// the migration runner. It holds no business rules.
package database

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Session settings applied to every pooled connection.
const (
	// StatementTimeout cancels any single statement that runs longer.
	StatementTimeout = 30 * time.Second
	// IdleInTxTimeout ends a session that holds a transaction open while
	// idle, so a stuck request cannot keep row locks forever.
	IdleInTxTimeout = 60 * time.Second

	connectTimeout = 5 * time.Second
)

// OpenDB opens a connection pool for dsn and checks it with a ping. Every
// connection runs in UTC with StatementTimeout and IdleInTxTimeout set. The
// caller must Close the pool.
func OpenDB(dsn string) (*pgxpool.Pool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse database config: %w", err)
	}
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.HealthCheckPeriod = time.Minute
	params := cfg.ConnConfig.RuntimeParams
	params["timezone"] = "UTC"
	params["application_name"] = "paysplit"
	params["statement_timeout"] = fmt.Sprint(StatementTimeout.Milliseconds())
	params["idle_in_transaction_session_timeout"] = fmt.Sprint(IdleInTxTimeout.Milliseconds())

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}

	if err = pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	return pool, nil
}
