package dbosutil

import (
	"context"
	"errors"
	"fmt"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

const (
	// cleanupWorkflow names the workflow every cleanup's schedule starts,
	// in DBOS's tables, where runs and schedules outlive the code that
	// made them.
	cleanupWorkflow = "amplop.cleanup"

	// maxCleanupBatches bounds one run's batches; what is left waits for
	// the next run.
	maxCleanupBatches = 100
)

// Interval is how often a cleanup runs.
type Interval int

const (
	// Hourly runs a cleanup every hour on the hour.
	Hourly Interval = iota + 1
	// Daily runs a cleanup every day at 02:00.
	Daily
)

// cleanupCrons are the intervals' crons, read in UTC: in a zone with a
// half-hour offset, local hours fall elsewhere. DBOS's cron has a seconds
// field first.
var cleanupCrons = map[Interval]string{
	Hourly: "0 0 * * * *",
	Daily:  "0 0 2 * * *",
}

// Batch deletes one bounded batch of expired rows, e.g. password reset's
// DeleteExpiredLinks method. It returns how many it deleted and whether
// more may remain.
type Batch func(ctx context.Context) (deleted int, more bool, err error)

// scheduledCleanup is the context of a cleanup's schedule: which cleanup
// its runs do. DBOS saves it with the schedule, so its key stays.
type scheduledCleanup struct {
	Cleanup string `json:"cleanup"`
}

// errUnknownCleanup means a run names a cleanup this worker does not have.
var errUnknownCleanup = errors.New("no such cleanup on this worker")

// cleanupStep is what one cleanup step deleted, as DBOS records it.
type cleanupStep struct {
	Deleted int
	More    bool
}

// AddCleanup adds the cleanup name, which deletes expired rows with batch,
// and saves its schedule, amplop.cleanup.<name>, firing every interval in
// UTC. It returns an error if name was added before or the worker has
// launched, and DBOS's error saving the schedule, naming the cleanup.
//
// DESIGN: Each cleanup has runs of its own, so one that fails fails only
// its run. Every schedule starts the one workflow amplop.cleanup with the
// cleanup's name in its context: DBOS registers at most one closure per
// function literal. A missed interval needs no run of its own: a run works
// through the backlog, up to maxCleanupBatches, and the next runs take the
// rest. Late runs DBOS starts together ([Worker.AddSchedule]) run side by
// side, which harms nothing, though two can count the same rows as deleted.
// Keep each name once released: it also names the cleanup's steps, and a
// run an earlier release started resumes on this code, where DBOS fails a
// step whose name differs from the one it recorded.
//
// NOTE: DBOS documents no end for a run whose workflow the worker that
// takes it does not register; v1.11.0 leaves it pending for good. So a
// workflow name stays registered once released.
func (w *Worker) AddCleanup(name string, batch Batch, every Interval) error {
	if w.launched {
		return errLaunched
	}
	if _, added := w.cleanups[name]; added {
		return fmt.Errorf("cleanup %s is added twice", name)
	}
	w.cleanups[name] = batch

	err := w.AddSchedule(dbos.ScheduleSpec{
		ScheduleName: cleanupWorkflow + "." + name,
		Schedule:     cleanupCrons[every],
		CronTimezone: "UTC",
		WorkflowName: cleanupWorkflow,
		Context:      scheduledCleanup{Cleanup: name},
	})
	if err != nil {
		return fmt.Errorf("cleanup %s: %w", name, err)
	}
	return nil
}

// registerCleanup registers the workflow every cleanup's schedule starts,
// and adds the kit's own cleanups. It returns DBOS's error saving a
// schedule.
func (w *Worker) registerCleanup() error {
	dbos.RegisterWorkflow(w.ctx, w.runCleanup, dbos.WithWorkflowName(cleanupWorkflow))
	return w.addWorkflowRunCleanups()
}

// runCleanup runs the cleanup input's schedule names once, and returns how
// many rows it deleted. A cleanup that fails is logged to the worker's
// logger and its error returned.
func (w *Worker) runCleanup(ctx dbos.Context, input dbos.ScheduledWorkflowInput) (int, error) {
	// DBOS does not log a run's error, so each failure here logs its own.
	scheduled, err := dbos.DecodeScheduleContext[scheduledCleanup](input)
	if err != nil {
		w.logger.WarnContext(ctx, "cleanup failed", "err", err)
		return 0, err
	}

	// A cleanup a newer release added, its run taken by this older worker
	// during an upgrade: fail the run, naming it.
	batch, ok := w.cleanups[scheduled.Cleanup]
	if !ok {
		err := fmt.Errorf("%w: %s", errUnknownCleanup, scheduled.Cleanup)
		w.logger.WarnContext(ctx, "cleanup failed", "cleanup", scheduled.Cleanup, "err", err)
		return 0, err
	}

	n, err := deleteBatches(ctx, scheduled.Cleanup, batch)
	if err != nil {
		w.logger.WarnContext(ctx, "cleanup failed", "cleanup", scheduled.Cleanup, "deleted", n, "err", err)
		return n, fmt.Errorf("delete expired %s: %w", scheduled.Cleanup, err)
	}
	if n > 0 {
		w.logger.InfoContext(ctx, "deleted expired rows", "cleanup", scheduled.Cleanup, "deleted", n)
	}
	return n, nil
}

// deleteBatches deletes the cleanup name's expired rows with batch, one
// batch per step, until a batch reports no more or [maxCleanupBatches]
// have run. It returns how many it deleted and the first step's error.
//
// DESIGN: Each batch is one step, so a worker that stops during a run
// resumes after the last finished batch, and deleting a batch again is
// harmless.
func deleteBatches(ctx dbos.Context, name string, batch Batch) (int, error) {
	total := 0
	for range maxCleanupBatches {
		b, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (cleanupStep, error) {
			n, more, err := batch(stepCtx)
			return cleanupStep{Deleted: n, More: more}, err
		}, dbos.WithStepName("delete expired "+name))
		if err != nil {
			return total, err
		}
		total += b.Deleted
		if !b.More {
			break
		}
	}
	return total, nil
}
