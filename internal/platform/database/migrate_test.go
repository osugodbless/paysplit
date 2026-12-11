package database_test

import (
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
)

var twoSteps = fstest.MapFS{
	"000001_a.up.sql":   {Data: []byte(`CREATE TABLE a (id int PRIMARY KEY);`)},
	"000001_a.down.sql": {Data: []byte(`DROP TABLE a;`)},
	// No IF NOT EXISTS on purpose: running this twice would fail.
	"000002_b.up.sql":   {Data: []byte(`CREATE TABLE b (id int PRIMARY KEY); INSERT INTO b VALUES (1);`)},
	"000002_b.down.sql": {Data: []byte(`DROP TABLE b;`)},
}

func newMigrator(t *testing.T, dsn string, fsys fstest.MapFS) *database.Migrator {
	t.Helper()
	m, err := database.NewMigrator(dsn, fsys)
	if err != nil {
		t.Fatalf("NewMigrator() = %v", err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Errorf("Close() = %v", err)
		}
	})
	return m
}

func tableExists(t *testing.T, dsn, table string) bool {
	t.Helper()
	pool, err := database.OpenDB(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var ok bool
	if err := pool.QueryRow(t.Context(), `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

func wantVersion(t *testing.T, m *database.Migrator, version uint, dirty bool) {
	t.Helper()
	v, d, err := m.Version()
	if err != nil || v != version || d != dirty {
		t.Fatalf("Version() = %d, %v, %v; want %d, %v, nil", v, d, err, version, dirty)
	}
}

func TestMigratorUpDownVersion(t *testing.T) {
	t.Parallel()
	_, dsn := dbtest.NewWithURL(t, nil)
	m := newMigrator(t, dsn, twoSteps)

	wantVersion(t, m, 0, false)

	if err := m.Up(); err != nil {
		t.Fatalf("Up() = %v", err)
	}
	wantVersion(t, m, 2, false)
	if !tableExists(t, dsn, "a") || !tableExists(t, dsn, "b") {
		t.Fatal("tables a and b not created")
	}

	if err := m.Up(); err != nil {
		t.Errorf("second Up() = %v, want nil (nothing to do)", err)
	}

	if err := m.Down(1); err != nil {
		t.Fatalf("Down(1) = %v", err)
	}
	wantVersion(t, m, 1, false)
	if tableExists(t, dsn, "b") || !tableExists(t, dsn, "a") {
		t.Error("Down(1) should drop b only")
	}

	// A non-positive count must never turn into steps up.
	for _, steps := range []int{0, -1} {
		if err := m.Down(steps); err == nil {
			t.Errorf("Down(%d) = nil, want an error", steps)
		}
		wantVersion(t, m, 1, false)
	}
}

func TestMigratorFailedFileLeavesNothingAndIsDirty(t *testing.T) {
	t.Parallel()
	_, dsn := dbtest.NewWithURL(t, nil)
	broken := fstest.MapFS{
		"000001_a.up.sql":   {Data: []byte(`CREATE TABLE a (id int);`)},
		"000001_a.down.sql": {Data: []byte(`DROP TABLE a;`)},
		// The first statement works, the second fails: the file is one
		// implicit transaction, so table c must not survive.
		"000002_bad.up.sql":   {Data: []byte(`CREATE TABLE c (id int); SELECT * FROM missing_table;`)},
		"000002_bad.down.sql": {Data: []byte(`DROP TABLE c;`)},
	}
	m := newMigrator(t, dsn, broken)

	err := m.Up()
	if err == nil || !strings.Contains(err.Error(), "missing_table") {
		t.Fatalf("Up() = %v, want the failing statement's error", err)
	}
	wantVersion(t, m, 2, true)
	if tableExists(t, dsn, "c") {
		t.Error("table c exists: the failed file was half applied")
	}
	if !tableExists(t, dsn, "a") {
		t.Error("table a missing: the good migration before it should stay")
	}
}

// Two processes migrating at once must take turns. Without the advisory
// lock, both would try CREATE TABLE and one would fail.
func TestConcurrentMigratorsTakeTurns(t *testing.T) {
	t.Parallel()
	_, dsn := dbtest.NewWithURL(t, nil)

	const n = 4
	migrators := make([]*database.Migrator, n)
	for i := range migrators {
		migrators[i] = newMigrator(t, dsn, twoSteps)
	}
	var wg sync.WaitGroup
	for i, m := range migrators {
		wg.Go(func() {
			if err := m.Up(); err != nil {
				t.Errorf("migrator %d Up() = %v", i, err)
			}
		})
	}
	wg.Wait()
	wantVersion(t, migrators[0], 2, false)

	pool, err := database.OpenDB(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM b`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Errorf("b has %d rows, want 1: a migration ran more than once", rows)
	}
}

func TestNewMigratorRejectsBadURLWithoutLeakingIt(t *testing.T) {
	t.Parallel()
	tests := []string{
		"mysql://user:pw-SECRET@localhost/db",
		"postgres://user:pw-SECRET@[::1",
	}
	for _, dsn := range tests {
		_, err := database.NewMigrator(dsn, twoSteps)
		if err == nil {
			t.Errorf("NewMigrator(%q) = nil error", dsn)
			continue
		}
		if strings.Contains(err.Error(), "pw-SECRET") {
			t.Errorf("error leaks the password: %v", err)
		}
	}
}

// Driver errors can repeat the URL. pgx masks the password itself; this
// pins that, since Migrator relies on it.
func TestNewMigratorDriverErrorsDoNotLeakPassword(t *testing.T) {
	t.Parallel()
	for name, dsn := range map[string]string{
		"unreachable server": "postgres://user:pw-SECRET@127.0.0.1:1/db?connect_timeout=1&sslmode=disable",
		"bad parameter":      "postgres://user:pw-SECRET@127.0.0.1:1/db?sslmode=bogus",
	} {
		_, err := database.NewMigrator(dsn, twoSteps)
		if err == nil {
			t.Errorf("%s: NewMigrator() = nil error", name)
			continue
		}
		if strings.Contains(err.Error(), "pw-SECRET") {
			t.Errorf("%s: error leaks the password: %v", name, err)
		}
	}
}

// An empty migrations folder (only non-migration files) is nothing to
// apply, so the app can boot before its first migration exists.
func TestMigratorUpWithNoMigrations(t *testing.T) {
	t.Parallel()
	noSQL := fstest.MapFS{"README.md": {Data: []byte("no migrations yet")}}
	_, dsn := dbtest.NewWithURL(t, noSQL) // dbtest runs Up itself

	m := newMigrator(t, dsn, noSQL)
	if err := m.Up(); err != nil {
		t.Fatalf("Up() with no migrations = %v", err)
	}
	wantVersion(t, m, 0, false)
}

// A database migrated further than the binary knows must not boot quietly.
func TestMigratorUpWithNoMigrationsRefusesMigratedDatabase(t *testing.T) {
	t.Parallel()
	_, dsn := dbtest.NewWithURL(t, twoSteps)

	m := newMigrator(t, dsn, fstest.MapFS{"README.md": {Data: []byte("x")}})
	err := m.Up()
	if err == nil || !strings.Contains(err.Error(), "version 2") {
		t.Errorf("Up() = %v, want an error naming version 2", err)
	}
}
