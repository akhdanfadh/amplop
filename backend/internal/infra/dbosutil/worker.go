package dbosutil

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5/pgxpool"

	"amplop/internal/infra/postgres"
)

// workerPoolSize is the size of the worker's pool, unless the address sets
// pool_max_conns: the size of the pool DBOS opens by default
// (docs.dbos.dev, Go configuration reference).
const workerPoolSize = 20

// ErrShutdownUnfinished reports that DBOS may still be running work in
// the process: a step past the time DBOS gives each stage of its
// shutdown, the whole shutdown past the time [Worker.Shutdown] gives it,
// or a failed [Worker.Launch], whose error does not say whether DBOS's
// teardown finished. The caller exits without waiting for that work; a
// step still running may go on saving and sending until the process
// ends, under the worker's ID.
var ErrShutdownUnfinished = errors.New("DBOS may have left work running; unfinished workflows resume at the next start")

// errLaunched means a worker was changed after its launch.
var errLaunched = errors.New("the worker has launched")

// overrides are DBOS's environment variables that replace the
// application version and executor ID set in its configuration.
var overrides = []string{"DBOS__APPVERSION", "DBOS__VMID"}

// Settings is the kit's own part of how a worker's jobs run.
// [DefaultSettings] returns amplop's values; a test changes them.
type Settings struct {
	// QueuePoll is how often a worker first looks in each of amplop's
	// queues for runs to take, and the shortest wait between looks. DBOS
	// saves it with the queue: a queue saved before keeps its own, unless
	// the queue is added with an option that saves it again.
	QueuePoll time.Duration
	// PauseSchedules makes a worker pause each schedule it saves, before
	// it launches, so none fires on its own, e.g. in a test that fires
	// them itself.
	PauseSchedules bool
}

// DefaultSettings returns amplop's settings.
func DefaultSettings() Settings {
	return Settings{
		// One second, DBOS's own default.
		QueuePoll: time.Second,
	}
}

// Worker runs the jobs added to it, and its schedules. Jobs are added
// before [Worker.Launch].
type Worker struct {
	ctx dbos.Context
	// pool is the worker's own, which [Worker.Shutdown] closes.
	pool     *pgxpool.Pool
	settings Settings
	logger   *slog.Logger
	// cleanups holds each added cleanup's batch by name, for the cleanup
	// workflow's runs.
	cleanups map[string]Batch
	// listened holds the queues [Worker.Listen] added, in order.
	listened []string
	// launched is set by [Worker.Launch]; nothing is added after it.
	launched bool
}

// NewWorker opens DBOS on the database that database names, as the
// executor id, without migrating it, on a pool of its own whose
// connections show as name in PostgreSQL's pg_stat_activity, with
// settings, registers the cleanup workflow, and adds the kit's own
// cleanups. It logs to logger. Only [Worker.Shutdown] stops it.
//
// It returns an error if the workflow tables are missing or older than
// the SDK needs, which amplop migrate fixes, if [postgres.OpenDBOS] refuses
// the address or the database, if the database does not answer, if
// DBOS__APPVERSION or DBOS__VMID is set, or if a schedule cannot be saved.
//
// DESIGN: DBOS resumes an executor's unfinished workflows only when an
// executor with the same id launches. A replaced or restarted worker keeps
// its id, so it resumes its predecessor's work; two workers running at
// once need different ids, or each would resume the other's. DBOS does not
// refuse the second one: the caller must, as server's Run does with a
// lock on id.
func NewWorker(database postgres.Settings, name, id string, settings Settings, logger *slog.Logger) (*Worker, error) {
	// 1. Refuse DBOS's own overrides: DBOS would silently resume other work
	// than applicationVersion and id select.
	for _, variable := range overrides {
		if os.Getenv(variable) != "" {
			return nil, fmt.Errorf("unset %s: amplop sets the application version and AMPLOP_WORKER_NAME itself", variable)
		}
	}

	// 2. Open the pool as amplop opens its others. Not a caller's context,
	// as step 3 says: each connection's own timeout bounds connecting, and
	// nothing bounds the reads that check the database.
	pool, err := postgres.OpenDBOS(context.Background(), database, name, workerPoolSize)
	if err != nil {
		return nil, err
	}

	// 3. Create the DBOS context. Not a caller's context: DBOS records a
	// workflow cancelled by anything but its own Shutdown as CANCELLED,
	// which no worker resumes.
	dbosCtx, err := dbos.NewContext(context.Background(), dbos.Config{
		AppName:            AppName,
		SystemDBPool:       pool,
		ApplicationVersion: applicationVersion,
		ExecutorID:         id,
		Logger:             logger,
		SkipMigrations:     true,
	})
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("open DBOS: %w", err)
	}

	// 4. Listen to no queue until a job adds its own: DBOS reads an empty
	// listen set as every queue.
	w := &Worker{ctx: dbosCtx, pool: pool, settings: settings, logger: logger, cleanups: map[string]Batch{}}
	dbos.ListenQueues(w.ctx, noQueue)

	// 5. Register the cleanup workflow, which DBOS needs before Launch,
	// and the kit's own cleanups.
	if err := w.registerCleanup(); err != nil {
		return nil, errors.Join(fmt.Errorf("schedule cleanup: %w", err), w.Shutdown())
	}
	return w, nil
}

// Context returns DBOS's context of the worker, on which a jobs package
// registers its workflows and runs their steps.
func (w *Worker) Context() dbos.Context {
	return w.ctx
}

// Launch resumes this worker's unfinished workflows, then starts running
// queued and scheduled work. Nothing can be added to the worker after it.
// It returns [ErrShutdownUnfinished], joined with DBOS's error, if DBOS
// cannot start.
func (w *Worker) Launch() error {
	// The cleanup workflow's runs read w.cleanups from DBOS's goroutines
	// from now on, so nothing may change it.
	w.launched = true
	err := dbos.Launch(w.ctx)
	if err == nil {
		return nil
	}

	// NOTE: DBOS tears a failed launch down, but its docs do not say
	// whether Launch's error reports work the teardown left running, so
	// every failure counts as unfinished. Once DBOS reports it, wrap only
	// a failure that left work running.
	return fmt.Errorf("%w: %w", ErrShutdownUnfinished, err)
}

// Shutdown stops new work and cancels running workflows, which stay pending and
// resume on the next [Worker.Launch] with the same id. It waits up to
// stageTimeout for each stage of DBOS's shutdown and up to shutdownBudget in
// all, then closes the worker's pool. It returns [ErrShutdownUnfinished],
// joined with DBOS's error if DBOS returned one, if DBOS left work running
// or is still shutting down, and leaves the pool open; the caller then
// exits without waiting for it.
func (w *Worker) Shutdown() error {
	done := make(chan error, 1)
	go func() { done <- dbos.Shutdown(w.ctx, stageTimeout) }()

	select {
	case err := <-done:
		// DBOS returns an error only when a stage outlasted stageTimeout,
		// naming what it left running. A step still running may hold a
		// connection, and closing the pool would wait for it.
		if err != nil {
			return fmt.Errorf("%w: %w", ErrShutdownUnfinished, err)
		}
		// DBOS closes only a pool it created (docs.dbos.dev, Go reference,
		// Shutdown).
		w.pool.Close()
		return nil
	case <-time.After(shutdownBudget):
		return ErrShutdownUnfinished
	}
}
