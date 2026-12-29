package server

import (
	"context"
	"log/slog"

	"amplop/internal/identity"
	"amplop/internal/infra/postgres"
	"amplop/internal/mail"
)

// Migrate brings the database the settings in database name up to this
// release, as [postgres.Migrate] does, with both areas' steps after a
// restore. It logs to logger and returns the first error.
func Migrate(ctx context.Context, database postgres.Settings, logger *slog.Logger) error {
	return postgres.Migrate(ctx, database, []postgres.RestoreSteps{identity.RestoreSteps(), mail.RestoreSteps()}, logger)
}
