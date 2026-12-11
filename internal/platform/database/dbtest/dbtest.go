// Package dbtest gives each test its own throwaway PostgreSQL database.
//
// Point TEST_DATABASE_URL at a local PostgreSQL server you can create
// databases on, for example the db-test service in compose.yaml:
//
//	TEST_DATABASE_URL=postgres://paysplit_test:paysplit_test@localhost:5433/postgres?sslmode=disable
//
// New creates a database with a random name on that server, applies the
// migrations, and drops it when the test ends. Tests never touch the
// development database, and parallel tests never see each other's rows.
//
// Without TEST_DATABASE_URL the test is skipped, so plain `go test` and the
// pre-commit hook stay fast and need no server. Set REQUIRE_DB_TESTS=1 (CI
// does) to turn that skip into a failure.
package dbtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/osugodbless/paysplit/internal/platform/database"
)

const (
	// EnvURL names the variable holding the test server URL.
	EnvURL = "TEST_DATABASE_URL"
	// EnvRequire makes a missing EnvURL fail the test instead of skipping it.
	EnvRequire = "REQUIRE_DB_TESTS"

	// NamePrefix starts the name of every database New creates.
	NamePrefix = "paysplit_test_"

	setupTimeout = 30 * time.Second
)

// New returns a pool on a fresh database with migrations applied (pass nil
// for none). The database is dropped, and the pool closed, when t ends.
func New(t testing.TB, migrations fs.FS) *pgxpool.Pool {
	t.Helper()
	pool, _ := NewWithURL(t, migrations)
	return pool
}

// NewWithURL is New, also returning the database URL, for tests that need
// their own connections (a second migrator, a raw pgx.Conn).
func NewWithURL(t testing.TB, migrations fs.FS) (*pgxpool.Pool, string) {
	t.Helper()
	adminURL := serverURL(t)

	ctx, cancel := context.WithTimeout(t.Context(), setupTimeout)
	defer cancel()

	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("dbtest: connect to %s: %v (is the test database running? try `make test-db-up`)", EnvURL, err)
	}

	name := NamePrefix + randomSuffix()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		_ = admin.Close(ctx)
		t.Fatalf("dbtest: create database: %v", err)
	}
	t.Cleanup(func() {
		// t.Context is done during cleanup; use a fresh bounded context.
		ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
		defer cancel()
		if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Errorf("dbtest: drop database %s: %v", name, err)
		}
		_ = admin.Close(ctx)
	})

	dsn := withDatabase(adminURL, name)
	if migrations != nil {
		mg, err := database.NewMigrator(dsn, migrations)
		if err != nil {
			t.Fatalf("dbtest: %v", err)
		}
		err = mg.Up()
		closeErr := mg.Close()
		if err != nil {
			t.Fatalf("dbtest: %v", err)
		}
		if closeErr != nil {
			t.Fatalf("dbtest: close migrator: %v", closeErr)
		}
	}

	pool, err := database.OpenDB(dsn)
	if err != nil {
		t.Fatalf("dbtest: %v", err)
	}
	t.Cleanup(pool.Close) // registered last, so it runs before the drop
	return pool, dsn
}

// serverURL returns the test server URL, skipping or failing the test when it
// is unset, and refusing anything that is not on this machine.
func serverURL(t testing.TB) string {
	t.Helper()
	raw := os.Getenv(EnvURL)
	if raw == "" {
		if os.Getenv(EnvRequire) != "" {
			t.Fatalf("dbtest: %s is set but %s is not", EnvRequire, EnvURL)
		}
		t.Skipf("dbtest: set %s to run database tests (see `make test-db-up`)", EnvURL)
	}
	if err := checkLocal(raw); err != nil {
		t.Fatalf("dbtest: %v", err)
	}
	return raw
}

// checkLocal refuses URLs that point anywhere but this machine, so a test
// run can never create or drop databases on a shared or remote server.
func checkLocal(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%s is not a valid URL", EnvURL) // never echo it: it holds a password
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return fmt.Errorf("%s scheme %q, want postgres", EnvURL, u.Scheme)
	}
	host := u.Hostname()
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return errors.New(EnvURL + " must point at localhost; dbtest creates and drops databases")
}

// withDatabase returns raw with its database name replaced.
func withDatabase(raw, name string) string {
	u, _ := url.Parse(raw) // already parsed by checkLocal
	u.Path = "/" + name
	return u.String()
}

func randomSuffix() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b) // crypto/rand.Read never fails (Go 1.24+)
	return hex.EncodeToString(b)
}
