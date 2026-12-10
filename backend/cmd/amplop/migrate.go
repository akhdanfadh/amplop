package main

import (
	"context"
	"log/slog"

	"amplop/internal/infra/config"
	"amplop/internal/infra/postgres"
)

// migrate applies pending database migrations, then exits. amplop start
// never migrates: a deploy runs migrate once before starting copies.
func migrate(ctx context.Context, logger *slog.Logger) error {
	database, err := config.Database()
	if err != nil {
		return err
	}
	return postgres.Migrate(ctx, database, logger)
}
