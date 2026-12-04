package main

import (
	"context"
	"log/slog"
	"time"

	"amplop/internal/infra/config"
	"amplop/internal/server"
)

// serve reads the settings, takes serve's port, and runs [server.Serve]
// until ctx is cancelled. It returns the first error.
func serve(ctx context.Context, logger *slog.Logger) error {
	cfg, listener, err := listenOn(func(cfg config.Config) string { return cfg.HTTPAddr })
	if err != nil {
		return err
	}
	return server.Serve(ctx, cfg, time.Now, logger, listener)
}
