package main

import (
	"context"
	"log/slog"

	"amplop/internal/server"
	"amplop/internal/util/microtime"
)

// start logs the version, reads the settings, takes the copy's port, and
// runs [server.Run] in the role the settings name, with amplop's waits and
// retries, until ctx is cancelled. It returns the first error.
func start(ctx context.Context, logger *slog.Logger) error {
	logVersion(ctx, logger)
	cfg, listener, err := listenOn()
	if err != nil {
		return err
	}
	return server.Run(ctx, cfg, server.DefaultJobs(), microtime.Now, logger, listener)
}
