package database_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
)

// fixtures is a small schema for unit of work tests. pairs has a deferred
// unique constraint, so a violation surfaces at COMMIT, not at INSERT.
var fixtures = fstest.MapFS{
	"000001_init.up.sql": {Data: []byte(`
CREATE TABLE items (id int PRIMARY KEY, note text NOT NULL);
CREATE TABLE pairs (
	k int NOT NULL,
	CONSTRAINT pairs_k_unique UNIQUE (k) DEFERRABLE INITIALLY DEFERRED
);`)},
	"000001_init.down.sql": {Data: []byte(`DROP TABLE pairs; DROP TABLE items;`)},
}

func insertItem(ctx context.Context, pool *pgxpool.Pool, id int) error {
	_, err := database.FromContext(ctx, pool).Exec(ctx, `INSERT INTO items (id, note) VALUES ($1, 'x')`, id)
	return err
}

func countItems(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM items`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func txID(ctx context.Context, t *testing.T, q database.Querier) int64 {
	t.Helper()
	var id int64
	if err := q.QueryRow(ctx, `SELECT txid_current()`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestDoCommits(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, fixtures)
	uow := database.NewUnitOfWork(pool)

	err := uow.Do(t.Context(), func(ctx context.Context) error {
		if err := insertItem(ctx, pool, 1); err != nil {
			return err
		}
		return insertItem(ctx, pool, 2)
	})
	if err != nil {
		t.Fatalf("Do() = %v", err)
	}
	if n := countItems(t, pool); n != 2 {
		t.Errorf("items = %d, want 2", n)
	}
}

func TestDoRollsBackOnErrorAndReturnsItUnchanged(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, fixtures)
	uow := database.NewUnitOfWork(pool)
	boom := fmt.Errorf("service: %w", errors.New("boom"))

	err := uow.Do(t.Context(), func(ctx context.Context) error {
		if err := insertItem(ctx, pool, 1); err != nil {
			return err
		}
		return boom
	})
	if err != boom {
		t.Fatalf("Do() = %v, want exactly the error fn returned", err)
	}
	if n := countItems(t, pool); n != 0 {
		t.Errorf("items = %d after rollback, want 0", n)
	}
}

func TestNestedDoJoinsOuterTransaction(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, fixtures)
	uow := database.NewUnitOfWork(pool)

	var outer, inner int64
	err := uow.Do(t.Context(), func(ctx context.Context) error {
		outer = txID(ctx, t, database.FromContext(ctx, pool))
		if err := insertItem(ctx, pool, 1); err != nil {
			return err
		}
		return uow.Do(ctx, func(ctx context.Context) error {
			inner = txID(ctx, t, database.FromContext(ctx, pool))
			return insertItem(ctx, pool, 2)
		})
	})
	if err != nil {
		t.Fatalf("Do() = %v", err)
	}
	if outer != inner {
		t.Errorf("nested Do ran in transaction %d, outer in %d; want the same", inner, outer)
	}
	if n := countItems(t, pool); n != 2 {
		t.Errorf("items = %d, want 2", n)
	}
}

func TestNestedErrorRollsBackEverything(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, fixtures)
	uow := database.NewUnitOfWork(pool)
	boom := errors.New("inner failed")

	err := uow.Do(t.Context(), func(ctx context.Context) error {
		if err := insertItem(ctx, pool, 1); err != nil {
			return err
		}
		return uow.Do(ctx, func(ctx context.Context) error {
			if err := insertItem(ctx, pool, 2); err != nil {
				return err
			}
			return boom
		})
	})
	if err != boom {
		t.Fatalf("Do() = %v, want %v", err, boom)
	}
	if n := countItems(t, pool); n != 0 {
		t.Errorf("items = %d, want 0: the outer insert must roll back too", n)
	}
}

// The contract warns about this: PostgreSQL aborts the whole transaction on
// a failed statement, so swallowing the error still fails the commit.
func TestSwallowedStatementErrorFailsCommit(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, fixtures)
	uow := database.NewUnitOfWork(pool)

	err := uow.Do(t.Context(), func(ctx context.Context) error {
		if err := insertItem(ctx, pool, 1); err != nil {
			return err
		}
		_ = insertItem(ctx, pool, 1) // duplicate key, error ignored on purpose
		return nil
	})
	if err == nil {
		t.Fatal("Do() = nil, want a commit error after a failed statement")
	}
	if n := countItems(t, pool); n != 0 {
		t.Errorf("items = %d, want 0", n)
	}
}

func TestCommitErrorIsReturnedAndNothingPersists(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, fixtures)
	uow := database.NewUnitOfWork(pool)

	err := uow.Do(t.Context(), func(ctx context.Context) error {
		q := database.FromContext(ctx, pool)
		// Both inserts succeed; the deferred unique check fails at COMMIT.
		_, err := q.Exec(ctx, `INSERT INTO pairs (k) VALUES (7), (7)`)
		return err
	})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != pgerrcode.UniqueViolation {
		t.Fatalf("Do() = %v, want a unique violation from COMMIT", err)
	}
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pairs`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("pairs = %d, want 0", n)
	}
}

func TestPanicRollsBackAndContinues(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, fixtures)
	uow := database.NewUnitOfWork(pool)

	func() {
		defer func() {
			if r := recover(); r != "kaboom" {
				t.Errorf("recover() = %v, want kaboom", r)
			}
		}()
		_ = uow.Do(t.Context(), func(ctx context.Context) error {
			if err := insertItem(ctx, pool, 1); err != nil {
				return err
			}
			panic("kaboom")
		})
	}()
	if n := countItems(t, pool); n != 0 {
		t.Errorf("items = %d after panic, want 0", n)
	}
	// The connection went back to the pool clean.
	if err := insertItem(t.Context(), pool, 2); err != nil {
		t.Errorf("pool unusable after panic: %v", err)
	}
}

func TestDoneContextFailsBeforeFn(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, fixtures)
	uow := database.NewUnitOfWork(pool)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ran := false
	err := uow.Do(ctx, func(context.Context) error { ran = true; return nil })
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Do() = %v, want context.Canceled", err)
	}
	if ran {
		t.Error("fn ran on a cancelled context")
	}
}

func TestFromContextOutsideDoUsesFallback(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, nil)
	if q := database.FromContext(t.Context(), pool); q != database.Querier(pool) {
		t.Fatalf("FromContext() = %T, want the pool", q)
	}
	// Two statements on the pool are two transactions.
	first, second := txID(t.Context(), t, pool), txID(t.Context(), t, pool)
	if first == second {
		t.Error("statements outside Do shared a transaction")
	}
}

func TestFromContextInsideDoReturnsTx(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, nil)
	uow := database.NewUnitOfWork(pool)
	err := uow.Do(t.Context(), func(ctx context.Context) error {
		if _, ok := database.FromContext(ctx, pool).(pgx.Tx); !ok {
			t.Errorf("FromContext() = %T inside Do, want pgx.Tx", database.FromContext(ctx, pool))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentDo(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, fixtures)
	uow := database.NewUnitOfWork(pool)

	const n = 20
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			err := uow.Do(t.Context(), func(ctx context.Context) error {
				if err := insertItem(ctx, pool, i); err != nil {
					return err
				}
				if i%2 == 1 {
					return errors.New("odd rolls back")
				}
				return nil
			})
			if (err != nil) != (i%2 == 1) {
				t.Errorf("Do(%d) = %v", i, err)
			}
		})
	}
	wg.Wait()
	if got := countItems(t, pool); got != n/2 {
		t.Errorf("items = %d, want %d", got, n/2)
	}
}
