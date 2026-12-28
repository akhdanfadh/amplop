package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"amplop/internal/identity"
	"amplop/internal/identity/identityjobs"
	"amplop/internal/infra/config"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/mail"
	"amplop/internal/mail/mailjobs"
	"amplop/internal/mail/search/meilisearch"
)

// prepareSearchTimeout bounds one attempt to apply the search index's
// settings, so an attempt that never ends is logged and asked again. A
// change to the settings reindexes every message, so it allows far more
// than an API request's time.
const prepareSearchTimeout = time.Minute

// searchSettingsRetry is the wait after a failed attempt to apply the
// search index's settings before the next one.
const searchSettingsRetry = time.Minute

// launchWait is how long a start of the background work may go on after a
// stop: far more than an ordinary one takes, which then ends by itself.
const launchWait = time.Second

// Jobs is how a copy's background work runs: the kit's settings, how each
// area's jobs wait and retry, how the search index's settings are retried,
// and how a stop cuts off a start of the work. [DefaultJobs] returns amplop's
// values; a test shortens them.
type Jobs struct {
	Kit      dbosutil.Settings
	Identity identityjobs.Waits
	Mail     mailjobs.Waits
	// SearchAttempt bounds one attempt to apply the search index's
	// settings, and SearchRetry is the wait after a failed one.
	SearchAttempt time.Duration
	SearchRetry   time.Duration
	// LaunchWait is how long a start of the background work may go on once
	// the copy is asked to stop.
	LaunchWait time.Duration
}

// DefaultJobs returns amplop's settings, waits, and retries.
func DefaultJobs() Jobs {
	return Jobs{
		Kit: dbosutil.DefaultSettings(), Identity: identityjobs.DefaultWaits(), Mail: mailjobs.DefaultWaits(),
		SearchAttempt: prepareSearchTimeout, SearchRetry: searchSettingsRetry,
		LaunchWait: launchWait,
	}
}

// startJobs opens DBOS on the database in cfg under the copy's name, with
// what [mountJobs] adds and the waits in jobs, and launches it: DBOS resumes
// the runs the name left unfinished, then takes queued and scheduled ones.
// It returns the launched worker, or the first error, joined with any
// error stopping DBOS; a failed launch wraps
// [dbosutil.ErrShutdownUnfinished]. A launch still running jobs.LaunchWait
// after ctx ended is cut short: startJobs then returns ctx's error,
// joined with [dbosutil.ErrShutdownUnfinished] if DBOS may have left work
// running.
func startJobs(ctx context.Context, cfg config.Config, jobs Jobs, identityArea *identity.Area, mailArea *mail.Area, attempts dbosutil.Batch, logger *slog.Logger) (*dbosutil.Worker, error) {
	w, err := dbosutil.NewWorker(ctx, cfg.Database, poolName(cfg)+dbosWorkerSuffix, cfg.WorkerName, jobs.Kit, logger)
	if err != nil {
		return nil, err
	}

	// While the database is away, DBOS tries again "indefinitely, until the
	// context is cancelled or shut down" (docs.dbos.dev, Go configuration
	// reference, "System database startup"), so a stop shuts it down. So does
	// the loss of the copy's name: once the database is back, DBOS would
	// resume the name's runs while another copy may be running them.
	//
	// NOTE: DBOS does not document a Shutdown beside a launch that is just
	// succeeding (v1.11.0 cancels the launch's work first, but may not wait for
	// all of it), so a launch gets jobs.LaunchWait to end by itself.
	launch := func() error { return launchJobs(w, jobs, identityArea, mailArea, attempts) }
	if err := launchUntil(ctx, jobs.LaunchWait, launch, w.Shutdown); err != nil {
		return nil, err
	}
	return w, nil
}

// launchUntil returns launch's error once it ends. If ctx ends first, launch
// gets wait more to end by itself; then shutdown ends it, and
// launchUntil returns ctx's error, joined with shutdown's, at once: launch may
// still be returning.
//
// NOTE: beside a launch that has just failed by itself,
// [dbosutil.Worker.Shutdown] says nil whatever still runs. No run is lost
// sight of: all that can fail in amplop's launch comes before DBOS starts to
// take runs. From DBOS's source (v1.11.0, Launch), not documented. dbosutil's
// TestWorkerLaunchFailedEarly holds that recovery comes first; on an upgrade,
// read Launch for a step that can fail after the queue runner starts.
func launchUntil(ctx context.Context, wait time.Duration, launch, shutdown func() error) error {
	launched := make(chan error, 1)
	go func() { launched <- launch() }()
	select {
	case err := <-launched:
		return err
	case <-ctx.Done():
	}
	select {
	case err := <-launched:
		return err
	case <-time.After(wait):
		// Not launch's error: a launch cut short always says that work may
		// be left running, while shutdown knows.
		return fmt.Errorf("start background work: %w", errors.Join(ctx.Err(), shutdown()))
	}
}

// launchJobs adds what [mountJobs] adds to w and launches it. It returns the
// first error, with w shut down.
func launchJobs(w *dbosutil.Worker, jobs Jobs, identityArea *identity.Area, mailArea *mail.Area, attempts dbosutil.Batch) error {
	if err := mountJobs(w, identityArea, mailArea, attempts, jobs); err != nil {
		return errors.Join(fmt.Errorf("register jobs: %w", err), w.Shutdown())
	}
	// Launch shuts DBOS down itself when it fails.
	if err := w.Launch(); err != nil {
		return fmt.Errorf("launch DBOS: %w", err)
	}
	return nil
}

// mountJobs adds each area's jobs to w, with the waits in jobs, and the
// cleanup of the attempts both areas' limits count, which attempts deletes a
// batch at a time. It returns the first error.
func mountJobs(w *dbosutil.Worker, identityArea *identity.Area, mailArea *mail.Area, attempts dbosutil.Batch, jobs Jobs) error {
	// Hourly: a row can hold a typed email and the address prefix of someone
	// who is no member.
	if err := w.AddCleanup("attempts", attempts, dbosutil.Hourly); err != nil {
		return fmt.Errorf("schedule attempts cleanup: %w", err)
	}
	if err := identityArea.MountJobs(w, jobs.Identity); err != nil {
		return err
	}
	return mailArea.MountJobs(w, jobs.Mail)
}

// stopJobs stops runner once ctx ends, which leaves unfinished runs
// pending for the name's next start, and returns a channel that receives
// the error stopping it. Without a runner the channel holds nil at once.
func stopJobs(ctx context.Context, runner *dbosutil.Worker) <-chan error {
	stopped := make(chan error, 1)
	if runner == nil {
		stopped <- nil
		return stopped
	}
	go func() {
		<-ctx.Done()
		stopped <- runner.Shutdown()
	}()
	return stopped
}

// applySearchSettings applies the search index's settings to every
// member's index in the background, until an attempt succeeds or ctx
// ends, each attempt bounded by jobs.SearchAttempt. It logs each failed
// attempt and tries again jobs.SearchRetry later: as a warning when the
// failure may pass by itself ([meilisearch.MayPass]), and otherwise as an
// error, naming Meilisearch's task and its error code when a task failed. It
// returns a function that ends the attempts and waits for them.
//
// DESIGN: the copy serves and runs jobs without waiting for the settings.
// Meilisearch processes tasks in the order they were enqueued, and a
// settings change reindexes the documents an index holds, so a write sent
// meanwhile is neither lost nor misordered. Until Meilisearch has applied
// them, a search on a field the settings add fails.
func applySearchSettings(ctx context.Context, index *meilisearch.Index, jobs Jobs, logger *slog.Logger) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			attempt, cancelAttempt := context.WithTimeout(ctx, jobs.SearchAttempt)
			err := index.Prepare(attempt)
			cancelAttempt()
			if err == nil {
				logger.InfoContext(ctx, "search settings applied")
				return
			}
			if ctx.Err() != nil {
				return
			}
			// A reindex can outlast an attempt with nothing wrong, so a
			// timed-out attempt is a warning; Meilisearch goes on with the
			// task, and the next attempt sends the settings again and waits
			// for that task, queued behind it. MayPass says which other
			// failures are warnings.
			level := slog.LevelError
			if meilisearch.MayPass(err) {
				level = slog.LevelWarn
			}
			logger.Log(ctx, level, "search settings not applied; trying again later", "err", err, "retry_in", jobs.SearchRetry)

			select {
			case <-ctx.Done():
				return
			case <-time.After(jobs.SearchRetry):
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
