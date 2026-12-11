package database

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5" // registers the pgx5:// driver
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

// Migrator applies the SQL migrations in a file system to a database, with
// golang-migrate. Files are named NNNN_name.up.sql and NNNN_name.down.sql.
//
// Every run holds a PostgreSQL advisory lock (pg_advisory_lock, keyed on the
// database and the schema_migrations table), so two processes migrating at
// once take turns instead of racing. Each file runs as one implicit
// transaction: a failing file leaves nothing half applied, but the version is
// marked dirty and needs a manual fix before the next run.
type Migrator struct {
	m *migrate.Migrate
	// empty is true when the source holds no *.up.sql file. golang-migrate
	// then fails Up with "file does not exist"; Migrator treats it as
	// nothing to apply instead.
	empty bool
}

// NewMigrator opens a migrator for the PostgreSQL URL dsn (postgres:// or
// postgresql://) and the migrations at the root of migrations. Files with
// other names are ignored.
func NewMigrator(dsn string, migrations fs.FS) (*Migrator, error) {
	ups, err := fs.Glob(migrations, "*.up.sql")
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	src, err := iofs.New(migrations, ".")
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	target, err := driverURL(dsn)
	if err != nil {
		return nil, err
	}
	m, err := migrate.NewWithSourceInstance("iofs", src, target)
	if err != nil {
		return nil, fmt.Errorf("open migrator: %w", err) // pgx masks the password in its errors; a test pins that
	}
	return &Migrator{m: m, empty: len(ups) == 0}, nil
}

// Up applies every pending migration. No pending migration, or no
// migrations at all, is not an error. A database already at a version the
// source does not have (it is ahead of this binary) is.
func (mg *Migrator) Up() error {
	if mg.empty {
		v, _, err := mg.Version()
		if err != nil {
			return err
		}
		if v != 0 {
			return fmt.Errorf("migrate up: database is at version %d, but there are no migrations", v)
		}
		return nil
	}
	if err := mg.m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("migrate up: %w", err)
	}
	return nil
}

// Down rolls back the last steps migrations.
func (mg *Migrator) Down(steps int) error {
	if steps < 1 {
		return fmt.Errorf("migrate down: steps must be at least 1, got %d", steps)
	}
	if err := mg.m.Steps(-steps); err != nil {
		return fmt.Errorf("migrate down: %w", err)
	}
	return nil
}

// Version returns the applied version (0 if none) and whether the last
// migration failed part way (dirty).
func (mg *Migrator) Version() (version uint, dirty bool, err error) {
	version, dirty, err = mg.m.Version()
	if errors.Is(err, migrate.ErrNilVersion) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("migration version: %w", err)
	}
	return version, dirty, nil
}

// Close releases the migrator's database connection.
func (mg *Migrator) Close() error {
	srcErr, dbErr := mg.m.Close()
	return errors.Join(srcErr, dbErr)
}

// driverURL turns a postgres:// URL into the pgx5:// form golang-migrate's
// pgx driver expects.
func driverURL(dsn string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", errors.New("database URL is not a valid URL") // never echo the URL: it holds a password
	}
	switch u.Scheme {
	case "postgres", "postgresql":
		u.Scheme = "pgx5"
		return u.String(), nil
	default:
		return "", fmt.Errorf("database URL scheme %q, want postgres or postgresql", u.Scheme)
	}
}
