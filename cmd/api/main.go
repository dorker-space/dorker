package main

import (
	"context"
	"log/slog"
	"os"

	"dorker/internal"
)

func main() {
	cfgPath := internal.LoadConfigPath()

	cfg, err := internal.LoadConfig(cfgPath)
	if err != nil {
		slog.Error("failed to load configuration", "path", cfgPath, "error", err)
		os.Exit(1)
	}

	app, err := internal.SetupHTTPServer(context.Background(), cfg)
	if err != nil {
		slog.Error("failed to initialize application", "error", err)
		os.Exit(1)
	}

	internal.GracefulShutdown(app)
}
