// Package app is the composition root: the only package that imports modules
// and providers. It builds the dependency graph and owns the HTTP server.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/clock"
	"github.com/osugodbless/paysplit/internal/platform/config"
	"github.com/osugodbless/paysplit/internal/platform/crypto"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/internal/providers/dojah"
	"github.com/osugodbless/paysplit/internal/providers/paystack"
	"github.com/osugodbless/paysplit/migrations"
)

// shutdownTimeout is how long in-flight requests get to finish after a stop
// signal. Hosts usually wait about 30s before killing the process.
const shutdownTimeout = 15 * time.Second

// App holds the long-lived resources of the running API.
type App struct {
	logger  *slog.Logger
	pool    *pgxpool.Pool
	server  *http.Server
	workers []func(context.Context) error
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

	hasher, err := crypto.NewPasswordHasher(crypto.DefaultBcryptCost)
	if err != nil {
		pool.Close()
		return nil, err
	}
	payments, err := paystack.New(cfg.Paystack.SecretKey.Reveal(), clock.System{})
	if err != nil {
		pool.Close()
		return nil, err
	}
	responder := httpx.NewResponder(logger)
	// Left a nil interface when Dojah is off, so the router reports it.
	var identity contracts.VerificationProvider
	if cfg.Dojah.Enabled() {
		identity, err = dojah.New(cfg.Dojah.AppID, cfg.Dojah.SecretKey.Reveal(), cfg.Dojah.BaseURL)
		if err != nil {
			pool.Close()
			return nil, err
		}
	} else {
		logger.Warn("identity verification is off: DOJAH_APP_ID, DOJAH_SECRET_KEY and DOJAH_BASE_URL are not set")
	}
	if cfg.KYC.IdentityHashKey == "" {
		logger.Warn("identity submission is off: KYC_IDENTITY_HASH_KEY is not set")
	}
	if cfg.Paystack.WebhookSecret == "" {
		logger.Warn("paystack webhooks are refused: PAYSTACK_WEBHOOK_SECRET is not set")
	}
	hooks := paystack.NewWebhookVerifier(cfg.Paystack.WebhookSecret.Reveal(), clock.System{})
	w, err := wire(cfg.Mail, cfg.KYC, payments, identity, hooks, pool, responder, logger, hasher, clock.System{})
	if err != nil {
		pool.Close()
		return nil, err
	}
	ready := map[string]func(context.Context) error{"database": pool.Ping}
	handler, err := routes(cfg.Server, logger, responder, ready, w.modules...)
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

	return &App{logger: logger, pool: pool, server: server, workers: w.workers}, nil
}

// Run serves HTTP until ctx is cancelled (a stop signal), then shuts down
// gracefully: it stops accepting connections and gives in-flight requests
// up to shutdownTimeout to finish. It returns nil after a clean shutdown.
func (a *App) Run(ctx context.Context) error {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", a.server.Addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	return a.serve(ctx, ln)
}

// serve runs the server on ln and the workers. The server goroutine ends
// when Serve returns, which Shutdown causes; the workers end when the server
// has stopped. serve waits for all of them before returning.
func (a *App) serve(ctx context.Context, ln net.Listener) error {
	workerCtx, stopWorkers := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer stopWorkers()
	for _, run := range a.workers {
		workers.Go(func() {
			if err := run(workerCtx); err != nil {
				a.logger.Error("worker stopped", "error", err)
			}
		})
	}

	a.logger.Info("server listening", "addr", ln.Addr().String())
	served := make(chan error, 1)
	go func() { served <- a.server.Serve(ln) }()

	select {
	case err := <-served:
		return err // Serve failed on its own; it never returns nil
	case <-ctx.Done():
	}

	a.logger.Info("shutting down", "timeout", shutdownTimeout.String())
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	shutdownErr := a.server.Shutdown(shutdownCtx)
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return errors.Join(err, shutdownErr)
	}
	if shutdownErr != nil {
		return fmt.Errorf("shutdown: %w", shutdownErr)
	}
	a.logger.Info("server stopped")
	return nil
}

// Close releases the database pool.
func (a *App) Close() {
	a.pool.Close()
}
