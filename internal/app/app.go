// Package app is the composition root: the only package that imports modules
// and providers. It builds the dependency graph and owns the HTTP server.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/osugodbless/paysplit/internal/platform/config"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/migrations"
)

// App holds the long-lived resources of the running API.
type App struct {
	logger *slog.Logger
	pool   *pgxpool.Pool
	server *http.Server
}

// Build applies pending migrations, connects to the database, wires every
// module and prepares the HTTP server. The caller must call Close when done.
func Build(cfg *config.AppConfig, logger *slog.Logger) (*App, error) {
	if err := runMigrations(cfg.DB.URL.Reveal(), migrations.FS, logger); err != nil {
		return nil, err
	}

	pool, err := database.OpenDB(cfg.DB.URL.Reveal())
	if err != nil {
		return nil, err
	}

	logger.Info("Database connected successfully")

	responder := httpx.NewResponder(logger)
	ready := map[string]func(context.Context) error{"database": pool.Ping}
	handler, err := routes(cfg.Server, logger, responder, ready, wireModules(pool, responder)...)
	if err != nil {
		pool.Close()
		return nil, err
	}

	server := &http.Server{
		Addr:              fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port),
		Handler:           handler,
		IdleTimeout:       120 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      10 * time.Second, // longer than requestTimeout
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}

	return &App{logger: logger, pool: pool, server: server}, nil
}

// Start serves HTTP until the server stops. It returns nil when the server
// was closed on purpose.
func (a *App) Start() error {
	a.logger.Info("Starting server", slog.String("addr", a.server.Addr))

	if err := a.server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	return nil
}

// Close releases the database pool.
func (a *App) Close() {
	a.pool.Close()
}
