package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"amplop/internal/identity"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
)

// EndMaintenance runs amplop end-maintenance on the database the settings in
// database name: it ends maintenance, dating the end by now, and writes to
// output what it did. It returns the ending's error, the one of
// [postgres.Open], or one saying the workflow tables cannot be opened. It also
// returns an error when output cannot be written, after maintenance has ended.
func EndMaintenance(ctx context.Context, database postgres.Settings, output io.Writer, now func() time.Time) error {
	pool, err := postgres.Open(ctx, database, "amplop end-maintenance")
	if err != nil {
		return err
	}
	defer pool.Close()

	// Identity's storage saves its jobs through a DBOS client. DBOS's progress
	// lines would only clutter the command's output.
	client, err := dbosutil.NewClient(ctx, database, "amplop end-maintenance dbos client", slog.New(slog.DiscardHandler))
	if err != nil {
		return errors.New("cannot open background work; run amplop migrate first")
	}
	defer client.Close() //nolint:errcheck // Only releases its connections; the command reports its own result.

	ended, afterRestore, err := identity.EndMaintenance(ctx, pool, client, now)
	if err != nil {
		return err
	}
	answer := "Done. Maintenance has ended, and everyone can use amplop again.\n"
	switch {
	case !ended:
		answer = "amplop is not under maintenance. Nothing changed.\n"
	case afterRestore:
		answer += `
Members, registration, and system email are as they were when the backup
was made: check them in the app.
`
	}
	_, err = io.WriteString(output, answer)
	return err
}
