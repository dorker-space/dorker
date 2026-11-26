package main

import (
	"context"
	"log/slog"
	"os"

	"dorker/internal"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	cfgPath := internal.LoadConfigPath()

	cfg, err := internal.LoadConfig(cfgPath)
	if err != nil {
		logger.Error("failed to load configuration", "path", cfgPath, "error", err)
		os.Exit(1)
	}

	app, err := internal.SetupHTTPServer(context.Background(), cfg, logger)
	if err != nil {
		logger.Error("failed to initialize application", "error", err)
		os.Exit(1)
	}

	internal.GracefulShutdown(app)
}
