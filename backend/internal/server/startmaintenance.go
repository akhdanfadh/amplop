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

// StartMaintenance runs amplop start-maintenance on the database the settings
// in database name: it starts maintenance, dating the start by now, and writes
// to output what it did. It returns the start's error, the one of
// [postgres.Open], or one saying the workflow tables cannot be opened. It also
// returns an error when output cannot be written, after maintenance has
// started.
func StartMaintenance(ctx context.Context, database postgres.Settings, output io.Writer, now func() time.Time) error {
	pool, err := postgres.Open(ctx, database, "amplop start-maintenance")
	if err != nil {
		return err
	}
	defer pool.Close()

	// Identity's storage takes a DBOS client, also for a write that saves no
	// job. DBOS's progress lines would only clutter the command's output.
	client, err := dbosutil.NewClient(ctx, database, "amplop start-maintenance dbos client", slog.New(slog.DiscardHandler))
	if err != nil {
		return errors.New("cannot open background work; run amplop migrate first")
	}
	defer client.Close() //nolint:errcheck // Only releases its connections; the command reports its own result.

	started, err := identity.StartMaintenance(ctx, pool, client, now)
	if err != nil {
		return err
	}
	answer := "amplop is already under maintenance. Nothing changed.\n"
	if started {
		answer = `Done. amplop is under maintenance: only administrators can use it, until
one of them ends maintenance in the app or you run amplop end-maintenance.
`
	}
	_, err = io.WriteString(output, answer)
	return err
}
