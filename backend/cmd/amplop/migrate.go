package main

import (
	"context"
	"log/slog"

	"amplop/internal/infra/config"
	"amplop/internal/server"
)

// migrate logs the version, brings the database up to this release, then
// exits, as its own step: it applies pending migrations and prepares a
// restored database for use. amplop start does the same before it serves.
func migrate(ctx context.Context, logger *slog.Logger) error {
	logVersion(ctx, logger)
	database, err := config.Database()
	if err != nil {
		return err
	}
	return server.Migrate(ctx, database, logger)
}
