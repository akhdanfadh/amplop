package dbosutil

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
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
	// shutdownOnce is shutdown, done once.
	shutdownOnce func() error
}

// NewWorker opens DBOS on the database that database names, as the
// executor id, without migrating it, on a pool of its own whose
// connections show as name in PostgreSQL's pg_stat_activity, with
// settings, registers the cleanup workflow, and adds the kit's own
// cleanups. It logs to logger. ctx's end stops only the opening: a worker
// NewWorker has returned stops only through [Worker.Shutdown].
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
func NewWorker(ctx context.Context, database postgres.Settings, name, id string, settings Settings, logger *slog.Logger) (*Worker, error) {
	// 1. Refuse DBOS's own overrides: DBOS would silently resume other work
	// than applicationVersion and id select.
	for _, variable := range overrides {
		if os.Getenv(variable) != "" {
			return nil, fmt.Errorf("unset %s: amplop sets the application version and AMPLOP_WORKER_NAME itself", variable)
		}
	}

	// 2. Open the pool as amplop opens its others.
	pool, err := postgres.OpenDBOS(ctx, database, name, workerPoolSize)
	if err != nil {
		return nil, err
	}

	var w *Worker
	err = openTied(ctx, func(opening context.Context) error {
		// 3. Create the DBOS context. Not on ctx: DBOS records a workflow
		// cancelled by anything but its own Shutdown as CANCELLED, which no
		// worker resumes. ctx's end may cancel it up to step 5, as no
		// workflow runs before Launch.
		dbosCtx, err := dbos.NewContext(opening, dbos.Config{
			AppName:            AppName,
			SystemDBPool:       pool,
			ApplicationVersion: applicationVersion,
			ExecutorID:         id,
			Logger:             logger,
			SkipMigrations:     true,
		})
		if err != nil {
			return err
		}

		// 4. Listen to no queue until a job adds its own: DBOS reads an empty
		// listen set as every queue.
		w = &Worker{ctx: dbosCtx, pool: pool, settings: settings, logger: logger, cleanups: map[string]Batch{}}
		w.shutdownOnce = sync.OnceValue(w.shutdown)
		dbos.ListenQueues(w.ctx, noQueue)

		// 5. Register the cleanup workflow, which DBOS needs before Launch,
		// and the kit's own cleanups.
		if err := w.registerCleanup(); err != nil {
			return fmt.Errorf("schedule cleanup: %w", err)
		}
		return nil
	})
	if err == nil {
		// From now on only Shutdown stops the worker.
		return w, nil
	}
	err = fmt.Errorf("open DBOS: %w", err)
	if w == nil {
		pool.Close()
		return nil, err
	}
	return nil, errors.Join(err, w.Shutdown())
}

// openTied runs open on a context that ctx's end cancels. Once open has
// returned, ctx's end no longer does, so what open opened lives on. It returns
// open's error, or ctx's if ctx ended first and open returned none: what it
// opened then sits on a cancelled context.
func openTied(ctx context.Context, open func(opening context.Context) error) error {
	opening, cancel := context.WithCancel(context.Background())
	untie := context.AfterFunc(ctx, cancel)
	err := open(opening)
	if ended := !untie(); ended && err == nil {
		return ctx.Err()
	}
	return err
}

// Context returns DBOS's context of the worker, on which a jobs package
// registers its workflows and runs their steps.
func (w *Worker) Context() dbos.Context {
	return w.ctx
}

// Launch resumes this worker's unfinished workflows, then starts running
// queued and scheduled work. Nothing can be added to the worker after it.
// It returns [ErrShutdownUnfinished], joined with DBOS's error, if DBOS
// cannot start. While the database is away it goes on trying until
// [Worker.Shutdown] is called from another goroutine, whose error then says
// whether work was left running, but for the case its comment names.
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
// stageTimeout for each stage of DBOS's shutdown and up to shutdownBudget for
// all of them, then closes the worker's pool, which waits for its
// connections. It returns [ErrShutdownUnfinished],
// joined with DBOS's error if DBOS returned one, if DBOS left work running
// or is still shutting down, and leaves the pool open; the caller then
// exits without waiting for it. Only the first call shuts the worker down;
// any other waits for it and returns the same.
//
// While DBOS undoes a [Worker.Launch] that failed by itself, Shutdown returns
// nil at once: Launch's own error then says that work may be left running.
func (w *Worker) Shutdown() error {
	// NOTE: DBOS itself answers a second call with nil at once, also while
	// the first still waits for work (v1.11.0, Shutdown's doc comment). Its
	// Launch makes the first call when it fails, with up to 30 s for each stage
	// (its source, not documented).
	return w.shutdownOnce()
}

// shutdown is [Worker.Shutdown], each time it is called.
func (w *Worker) shutdown() error {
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
