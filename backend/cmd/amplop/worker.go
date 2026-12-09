package main

import (
	"context"
	"log/slog"

	"amplop/internal/infra/config"
	"amplop/internal/server"
	"amplop/internal/util/microtime"
)

// worker reads the settings, takes the worker's port, and runs
// [server.RunWorker] with amplop's waits and retries until ctx is
// cancelled. It returns the first error.
func worker(ctx context.Context, logger *slog.Logger) error {
	cfg, listener, err := listenOn(func(cfg config.Config) string { return cfg.WorkerHTTPAddr })
	if err != nil {
		return err
	}
	return server.RunWorker(ctx, cfg, server.DefaultJobs(), microtime.Now, logger, listener)
}
