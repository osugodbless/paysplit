package migrations

import (
	"io/fs"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
)

// TestMigrationsReverse applies every migration, rolls all of them back,
// and applies them again. A down file that misses something its up file
// created fails the second apply (or leaves objects behind, which the
// schema count catches).
func TestMigrationsReverse(t *testing.T) {
	t.Parallel()
	ups, err := fs.Glob(FS, "*.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if len(ups) == 0 {
		t.Skip("no migrations yet")
	}
	pool, dsn := dbtest.NewWithURL(t, FS) // applies every up

	baseline := objectCount(t, pool, "after up")
	m, err := database.NewMigrator(dsn, FS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })

	if err := m.Down(len(ups)); err != nil {
		t.Fatalf("down all: %v", err)
	}
	if v, dirty, err := m.Version(); err != nil || v != 0 || dirty {
		t.Fatalf("after down: version %d dirty %v err %v, want 0", v, dirty, err)
	}
	if n := objectCount(t, pool, "after down"); n != 0 {
		t.Errorf("down left %d objects in the app schemas, want 0", n)
	}

	if err := m.Up(); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if n := objectCount(t, pool, "after up again"); n != baseline {
		t.Errorf("objects after up again = %d, first up = %d", n, baseline)
	}
}

// objectCount counts the schemas, relations (tables, indexes, sequences,
// views) and functions the migrations own: everything outside the system
// schemas and public, where golang-migrate keeps its own table.
func objectCount(t *testing.T, pool *pgxpool.Pool, label string) int {
	t.Helper()
	var n int
	err := pool.QueryRow(t.Context(), `
		SELECT
		  (SELECT count(*) FROM pg_namespace n
		     WHERE n.nspname NOT IN ('public', 'information_schema') AND n.nspname NOT LIKE 'pg\_%')
		+ (SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		     WHERE n.nspname NOT IN ('public', 'information_schema') AND n.nspname NOT LIKE 'pg\_%')
		+ (SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		     WHERE n.nspname NOT IN ('public', 'information_schema') AND n.nspname NOT LIKE 'pg\_%')`).Scan(&n)
	if err != nil {
		t.Fatalf("%s: count objects: %v", label, err)
	}
	return n
}
