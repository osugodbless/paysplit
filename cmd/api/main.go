package main

import (
	"log/slog"
	"os"
	"time"

	"github.com/osugodbless/paysplit/internal/app"
	"github.com/osugodbless/paysplit/internal/platform/config"
)

func init() {
	time.Local = time.UTC
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{}))

	cfg, err := config.Load()
	if err != nil {
		logger.Error(err.Error())
		os.Exit(1)
	}

	a, err := app.Build(cfg, logger)
	if err != nil {
		logger.Error(err.Error())
		os.Exit(1)
	}
	defer a.Close()

	if err := a.Start(); err != nil {
		logger.Error(err.Error())
		os.Exit(1)
	}

}
