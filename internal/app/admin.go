package app

import (
	"context"
	"io"
	"log/slog"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/modules/audit"
	"github.com/osugodbless/paysplit/internal/modules/auth"
	"github.com/osugodbless/paysplit/internal/modules/notify"
	"github.com/osugodbless/paysplit/internal/platform/clock"
	"github.com/osugodbless/paysplit/internal/platform/crypto"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/providers/mailer"
	"github.com/osugodbless/paysplit/migrations"
)

// CreateAdmin migrates the database at dsn and adds an admin account. It
// sends no email, so it needs no mail configuration.
func CreateAdmin(ctx context.Context, dsn string, logger *slog.Logger, in contracts.CreateAdminInput) (*contracts.User, error) {
	if err := runMigrations(dsn, migrations.FS, logger); err != nil {
		return nil, err
	}
	pool, err := database.OpenDB(dsn) //nolint:contextcheck // OpenDB bounds its own connect with a timeout
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	hasher, err := crypto.NewPasswordHasher(crypto.DefaultBcryptCost)
	if err != nil {
		return nil, err
	}
	uow := database.NewUnitOfWork(pool)
	clk := clock.System{}
	ids := contracts.IDGenerator(uuid.NewV7)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	notifications := notify.New(notify.Deps{DB: pool, UoW: uow, Clock: clk, IDs: ids, Users: auth.NewDirectory(pool),
		Mailer: mailer.NewLog(quiet), Log: quiet})
	accounts := auth.New(auth.Deps{DB: pool, UoW: uow, Hasher: hasher, Notifier: notifications.Notifier(),
		Auditor: audit.New(audit.Deps{DB: pool, Clock: clk, IDs: ids}).Auditor(), Clock: clk, IDs: ids})
	return accounts.Admins().CreateAdmin(ctx, in)
}
