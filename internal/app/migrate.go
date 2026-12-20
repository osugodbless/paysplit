package app

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strconv"
	"strings"

	"github.com/osugodbless/paysplit/internal/platform/database"
)

// runMigrations applies every pending migration in fsys before the API
// serves. golang-migrate holds a PostgreSQL advisory lock for the run, so
// instances starting together take turns. A dirty database (a migration
// failed part way) stops startup: it needs a manual fix first.
func runMigrations(dsn string, fsys fs.FS, log *slog.Logger) (err error) {
	m, err := database.NewMigrator(dsn, fsys)
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	defer func() { err = errors.Join(err, m.Close()) }()

	from, dirty, err := m.Version()
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	if dirty {
		return fmt.Errorf("migrations: database is dirty at version %d; fix the schema by hand and force the version before starting", from)
	}
	latest, err := latestMigration(fsys)
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	if from > latest {
		return fmt.Errorf("migrations: the database is at migration %d, newer than this build's latest (%d); "+
			"build this program from the current code and run it again", from, latest)
	}
	if err := m.Up(); err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	to, _, err := m.Version()
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	log.Info("migrations applied", "from_version", from, "version", to)
	return nil
}

// latestMigration is the highest version among fsys's up migrations, or 0.
func latestMigration(fsys fs.FS) (uint, error) {
	names, err := fs.Glob(fsys, "*.up.sql")
	if err != nil {
		return 0, err
	}
	var latest uint
	for _, name := range names {
		digits, _, ok := strings.Cut(name, "_")
		if !ok {
			continue
		}
		v, err := strconv.ParseUint(digits, 10, 64)
		if err != nil {
			continue
		}
		latest = max(latest, uint(v))
	}
	return latest, nil
}
