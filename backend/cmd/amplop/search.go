package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"time"

	"amplop/internal/infra/config"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/mail/mailjobs"
)

// rebuildSearchTimeout bounds how long amplop rebuild-search waits for the
// worker's rebuild, amplop's choice: a small install's mail rebuilds in
// minutes, and a member's rebuild can wait behind the member's live index run
// while that retries, about an hour when Meilisearch is down. The wait can
// end first: Meilisearch may answer and apply nothing, which holds each run
// for over two hours, and members are rebuilt one after another.
const rebuildSearchTimeout = 2 * time.Hour

// rebuildSearch asks the worker to rebuild every member's search index,
// waits until it ends, and writes what it did to out. It returns the
// rebuild's error, which names the members whose rebuild failed, or an
// error saying it stopped waiting, as when ctx ends first; the rebuild
// then goes on in the worker. Running it again is safe.
func rebuildSearch(ctx context.Context, out io.Writer) error {
	database, err := config.Database()
	if err != nil {
		return err
	}
	// DBOS's progress lines would only clutter the command's output.
	client, err := dbosutil.NewClient(ctx, database, "amplop rebuild-search dbos client", slog.New(slog.DiscardHandler))
	if err != nil {
		return fmt.Errorf("open DBOS client: %w", err)
	}
	defer client.Close() //nolint:errcheck // Only releases its connections; the command reports its own result.

	if _, err := fmt.Fprintln(out, "Waiting for the worker to rebuild every member's search index."); err != nil {
		return err
	}
	rebuilt, err := mailjobs.NewClient(client).RebuildSearch(ctx, rebuildSearchTimeout)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Rebuilt %d members' search indexes: %d messages written, %d leftover documents checked, %d removed members' indexes deleted.\n",
		rebuilt.Members, rebuilt.Messages, rebuilt.Leftovers, rebuilt.Removed)
	return err
}
