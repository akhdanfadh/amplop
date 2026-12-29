package main

import (
	"context"
	"log/slog"

	"amplop/internal/infra/config"
	"amplop/internal/infra/postgres"
)

// migrate applies pending database migrations, then exits, as its own step:
// amplop start applies them too, before it serves.
func migrate(ctx context.Context, logger *slog.Logger) error {
	database, err := config.Database()
	if err != nil {
		return err
	}
	return postgres.Migrate(ctx, database, nil, logger)
}
