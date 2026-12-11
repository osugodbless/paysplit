package main

import (
	"log/slog"
	"os"
	"time"

	"github.com/osugodbless/paysplit/internal/app"
	"github.com/osugodbless/paysplit/internal/platform/config"
	"github.com/osugodbless/paysplit/internal/platform/logx"
)

func init() {
	time.Local = time.UTC
}

func main() {
	// Logs before the configuration is known go out at info level.
	logger := logx.New(os.Stdout, slog.LevelInfo)

	cfg, err := config.Load()
	if err != nil {
		logger.Error("cannot start: invalid configuration", "error", err)
		os.Exit(1)
	}
	logger = logx.New(os.Stdout, cfg.Log.Level)

	a, err := app.Build(cfg, logger)
	if err != nil {
		logger.Error("cannot start", "error", err)
		os.Exit(1)
	}
	defer a.Close()

	if err := a.Start(); err != nil {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}
