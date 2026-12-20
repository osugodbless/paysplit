package app

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/migrations"
)

var noMigrations = fstest.MapFS{"README.md": {Data: []byte("x")}}

var bootMigrations = fstest.MapFS{
	"000001_a.up.sql":   {Data: []byte(`CREATE TABLE a (id int PRIMARY KEY);`)},
	"000001_a.down.sql": {Data: []byte(`DROP TABLE a;`)},
	"000002_b.up.sql":   {Data: []byte(`CREATE TABLE b (id int PRIMARY KEY);`)},
	"000002_b.down.sql": {Data: []byte(`DROP TABLE b;`)},
}

func TestRunMigrationsOnBoot(t *testing.T) {
	t.Parallel()
	pool, dsn := dbtest.NewWithURL(t, noMigrations)
	logs := &bytes.Buffer{}
	log := slog.New(slog.NewJSONHandler(logs, nil))

	if err := runMigrations(dsn, bootMigrations, log); err != nil {
		t.Fatalf("first boot: %v", err)
	}
	if !strings.Contains(logs.String(), `"from_version":0,"version":2`) {
		t.Errorf("log = %s, want from 0 to 2", logs)
	}
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM information_schema.tables WHERE table_name IN ('a','b')`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("tables created = %d, %v; want 2", n, err)
	}

	// A restart applies nothing.
	logs.Reset()
	if err := runMigrations(dsn, bootMigrations, log); err != nil {
		t.Fatalf("second boot: %v", err)
	}
	if !strings.Contains(logs.String(), `"from_version":2,"version":2`) {
		t.Errorf("log = %s, want from 2 to 2", logs)
	}
}

// A build older than the database, such as an old paysplit-admin binary,
// stops with a message that says so, and changes nothing.
func TestRunMigrationsRefusesANewerDatabase(t *testing.T) {
	t.Parallel()
	pool, dsn := dbtest.NewWithURL(t, noMigrations)
	if err := runMigrations(dsn, bootMigrations, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	older := fstest.MapFS{
		"000001_a.up.sql":   bootMigrations["000001_a.up.sql"],
		"000001_a.down.sql": bootMigrations["000001_a.down.sql"],
	}
	err := runMigrations(dsn, older, slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "the database is at migration 2, newer than this build's latest (1)") {
		t.Fatalf("older build: %v", err)
	}
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM information_schema.tables WHERE table_name IN ('a','b')`).Scan(&n); err != nil || n != 2 {
		t.Errorf("tables after the refusal = %d, %v; want 2", n, err)
	}
	if latest, err := latestMigration(migrations.FS); err != nil || latest < 37 {
		t.Errorf("latest embedded migration = %d, %v", latest, err)
	}
}

func TestRunMigrationsRefusesDirtyDatabase(t *testing.T) {
	t.Parallel()
	_, dsn := dbtest.NewWithURL(t, noMigrations)
	broken := fstest.MapFS{
		"000001_a.up.sql":   {Data: []byte(`CREATE TABLE a (id int PRIMARY KEY); SELECT no_such_function();`)},
		"000001_a.down.sql": {Data: []byte(`DROP TABLE a;`)},
	}
	if err := runMigrations(dsn, broken, slog.New(slog.DiscardHandler)); err == nil {
		t.Fatal("a failing migration booted")
	}
	// The next boot must stop on the dirty version, not retry blindly.
	err := runMigrations(dsn, broken, slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "dirty at version 1") {
		t.Errorf("second boot = %v, want a dirty-database error", err)
	}
}

func TestRunMigrationsBadURL(t *testing.T) {
	t.Parallel()
	err := runMigrations("mysql://u:pw-SECRET@localhost/db", noMigrations, slog.New(slog.DiscardHandler))
	if err == nil || strings.Contains(err.Error(), "pw-SECRET") {
		t.Errorf("runMigrations(bad URL) = %v, want an error without the password", err)
	}
}

// The real embedded migrations apply cleanly to an empty database, and
// what they create is reachable through the app's own pool settings.
func TestEmbeddedMigrationsApply(t *testing.T) {
	t.Parallel()
	_, dsn := dbtest.NewWithURL(t, noMigrations)
	if err := runMigrations(dsn, migrations.FS, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("embedded migrations: %v", err)
	}
	pool, err := database.OpenDB(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := pool.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
}
