package main

import (
	"context"
	"log/slog"

	"amplop/internal/infra/config"
	"amplop/internal/repository/postgres"
)

// migrate applies pending database migrations, then exits. serve never
// migrates: a deploy runs migrate once before starting servers.
func migrate(ctx context.Context, logger *slog.Logger) error {
	url, err := config.DatabaseURL()
	if err != nil {
		return err
	}
	return postgres.Migrate(ctx, url.Reveal(), logger)
}
