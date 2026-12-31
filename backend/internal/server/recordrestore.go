package server

import (
	"context"
	"fmt"
	"io"
	"time"

	"amplop/internal/infra/postgres"
)

// RecordRestore runs amplop record-restore on the database the settings in
// database name: it records at now that the database was restored, so the
// next update prepares it for use, and writes to output what comes next. It
// changes nothing and returns an error while a copy of amplop runs on the
// database, or when it holds nothing of amplop's. It also returns an error when
// output cannot be written, after the restore is recorded.
func RecordRestore(ctx context.Context, database postgres.Settings, output io.Writer, now func() time.Time) error {
	name, err := postgres.ConnectAndRecordRestore(ctx, database, "amplop record-restore", now())
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(output, `Done. amplop now knows that the database %q was restored.

Once you start amplop:
- Everyone has to sign in again.
- amplop is under maintenance: only administrators can sign in, until one of
  them ends it in the app or you run amplop end-maintenance.
- When maintenance ends, members' old passwords stop working: each chooses a
  new one through an emailed link, which needs a test message sent in the app
  first. After a planned move, an administrator can keep the old ones instead,
  in the app, on the page Restored from a backup.
- An administrator without two-factor authentication needs a new password
  before signing in: run amplop recover-admin <email>.
- Messages that were waiting to be sent when the backup was made will not
  go out. Their senders find them in the Outbox and can send them again.
- Once maintenance has ended, everyone whose account was in the backup gets a
  notice in amplop that says what to check.
- If system email has passed a test, amplop emails administrators about the
  restore as it starts, and everyone else who is active when maintenance ends.
`, name)
	return err
}
