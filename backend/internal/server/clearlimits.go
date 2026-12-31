package server

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/attemptstore"
)

// clearedLimits are the limits amplop clear-limits clears, in the order it
// prints them, each with what it counts, in the words of the deploy guide's
// table of limits.
var clearedLimits = []struct {
	limit  attemptstore.Limit
	counts string
}{
	{attemptstore.SignIn, "Wrong passwords and setup tokens"},
	{attemptstore.TOTP, "Wrong authenticator and backup codes"},
	{attemptstore.Registration, "Registration emails"},
	{attemptstore.ResetRequest, "Password reset requests"},
	{attemptstore.ResetLink, "Password reset links"},
	{attemptstore.VerificationLink, "Email verification links"},
	{attemptstore.Sending, "Messages sent"},
	{attemptstore.TestMessage, "Test messages of system email"},
}

// ClearLimits runs amplop clear-limits on the database the settings in
// database name: it deletes every attempt that amplop's limits count,
// records that in the audit log, and writes to output how many still
// counted at now, for each limit. The limits that keep no attempts, e.g.
// the one on running searches, stay as they are. It returns an error when the
// database cannot be opened or the delete fails, which then deleted nothing,
// or when output cannot be written, after the attempts are gone.
func ClearLimits(ctx context.Context, database postgres.Settings, output io.Writer, now func() time.Time) error {
	pool, err := postgres.Open(ctx, database, "amplop clear-limits")
	if err != nil {
		return err
	}
	defer pool.Close()

	counted, err := attemptstore.DeleteAll(ctx, pool, now())
	if err != nil {
		return err
	}
	width := 0
	for _, cleared := range clearedLimits {
		width = max(width, len(cleared.counts))
	}
	var summary strings.Builder
	summary.WriteString("Cleared what these limits had counted:\n")
	for _, cleared := range clearedLimits {
		// A limit that counted nothing shows its 0: it was refusing nobody.
		fmt.Fprintf(&summary, "  %-*s  %d\n", width, cleared.counts, counted[cleared.limit])
	}
	// An operator whose member one of these refuses would otherwise look for
	// the reason in the lines above.
	summary.WriteString("Not cleared: unfinished Gmail connections, syncing by hand, running searches,\n" +
		"and bursts of requests. They clear themselves within minutes.\n")
	_, err = io.WriteString(output, summary.String())
	return err
}
