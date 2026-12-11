package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/osugodbless/paysplit/internal/app"
	"github.com/osugodbless/paysplit/internal/platform/config"
	"github.com/osugodbless/paysplit/internal/platform/logx"
)

func init() {
	time.Local = time.UTC
}

func main() {
	if err := run(); err != nil {
		os.Exit(1)
	}
}

// run starts the API and blocks until SIGINT or SIGTERM, then shuts down
// gracefully. Every error is logged before it is returned.
func run() error {
	// Logs before the configuration is known go out at info level.
	logger := logx.New(os.Stdout, slog.LevelInfo)

	cfg, err := config.Load()
	if err != nil {
		logger.Error("cannot start: invalid configuration", "error", err)
		return err
	}
	logger = logx.New(os.Stdout, cfg.Log.Level)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	a, err := app.Build(cfg, logger)
	if err != nil {
		logger.Error("cannot start", "error", err)
		return err
	}
	defer a.Close()

	if err := a.Run(ctx); err != nil {
		logger.Error("server stopped", "error", err)
		return err
	}
	return nil
}
