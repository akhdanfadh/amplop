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
// output what it did. It returns the ending's error, or in its place one that
// says what to do when the end needs a test message, the error of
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

	ending, err := identity.EndMaintenance(ctx, pool, client, now)
	if errors.Is(err, identity.ErrSystemEmailNotTested) {
		message := "amplop is still under maintenance: members choose a new password through an emailed link, and system email has passed no test message since the restore. "
		// The first step comes first: without a new password the administrator
		// can't sign in to do the rest.
		if ending.AdminExpired {
			message += "The administrator's password no longer works, so first run amplop recover-admin <email>. Then sign in to the app, send a test message in System email, and run this again. "
		} else {
			message += "Sign in to the app, send a test message in System email, and run this again. "
		}
		message += "If the backup has everyone's newest password, e.g. after a planned move, you can keep the old ones instead, on the page Restored from a backup"
		return errors.New(message)
	}
	if err != nil {
		return err
	}
	answer := "Done. Maintenance has ended, and everyone can use amplop again.\n"
	switch {
	case !ending.Ended:
		answer = "amplop is not under maintenance. Nothing changed.\n"
	case ending.MemberPasswords == identity.PasswordsKept:
		answer = `Done. Maintenance has ended. Members can sign in again, with the
password they had when the backup was made.
`
	case ending.MemberPasswords == identity.PasswordsExpired:
		answer = `Done. Maintenance has ended. Members choose a new password, through an
emailed link, before they can sign in again.`
		if ending.AdminExpired {
			answer += ` The administrator needs a
new password too: run amplop recover-admin <email>.`
		}
		answer += "\n"
	// With no member, so nobody but the administrator to name.
	case ending.AdminExpired:
		answer = `Done. Maintenance has ended. The administrator needs a new password to
sign in: run amplop recover-admin <email>.
`
	}
	if ending.AfterRestore {
		answer += `
Members, registration, and system email are as they were when the backup
was made: check them in the app. If system email has passed a test, amplop
now emails everyone who is active and wasn't emailed about the restore yet.
`
	}
	_, err = io.WriteString(output, answer)
	return err
}
