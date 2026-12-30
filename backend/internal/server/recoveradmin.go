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
	"amplop/internal/util/sensitive"
)

// RecoveryOptions says what a recovery does beyond the account.
type RecoveryOptions = identity.RecoveryOptions

// RecoverAdmin runs amplop recover-admin for the administrator with email, as
// options asks, on the database the settings in database name. It reads the new
// password from input, or with readPassword when set (a terminal, which
// also asks to continue), writes to output, and dates the recovery by
// now. It returns the recovery's error, the one of [postgres.Open], or one
// saying the workflow tables cannot be opened.
func RecoverAdmin(ctx context.Context, database postgres.Settings, email string, options RecoveryOptions, input io.Reader, output io.Writer, readPassword func() (sensitive.Text, error), now func() time.Time) error {
	pool, err := postgres.Open(ctx, database, "amplop recover-admin")
	if err != nil {
		return err
	}
	defer pool.Close()

	// A DBOS client saves the notice for the worker in the recovery's
	// transaction. DBOS's progress lines would only clutter the command's
	// output.
	client, err := dbosutil.NewClient(ctx, database, "amplop recover-admin dbos client", slog.New(slog.DiscardHandler))
	if err != nil {
		return errors.New("cannot open background work for recovery; run amplop migrate first")
	}
	defer client.Close() //nolint:errcheck // Only releases its connections; the command reports its own result.

	return identity.RecoverAdmin(ctx, pool, client, email, options, input, output, readPassword, now)
}
