package dbos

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
	// Not at 03:00, when the nightly search rebuild reads the content
	// store the content sweep lists. amplop's choice.
	Daily: "0 0 2 * * *",
}

// Batch deletes one bounded batch of expired rows, e.g.
// emailverification.Cleanup.DeleteExpired. It returns how many it deleted
// and whether more may remain.
type Batch func(ctx context.Context) (deleted int, more bool, err error)

// expired deletes one bounded batch of a feature's expired rows, e.g.
// emailverification.Cleanup.
type expired interface {
	// DeleteExpired returns how many rows it deleted and whether more may
	// remain.
	DeleteExpired(ctx context.Context) (int, bool, error)
}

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
// UTC. It returns an error if name was added before, and DBOS's error
// saving the schedule, naming the cleanup.
//
// DESIGN: Each cleanup has runs of its own, so one that fails fails only
// its run. Every schedule starts the one workflow amplop.cleanup with the
// cleanup's name in its context: DBOS registers at most one closure per
// function literal. A missed interval is not made up: a run works through
// the backlog, up to maxCleanupBatches, and the next runs take the rest.
// Keep each name once released: it also names the cleanup's steps, and a
// run an earlier release started resumes on this code, where DBOS fails a
// step whose name differs from the one it recorded.
//
// NOTE: DBOS documents no end for a run whose workflow the worker that
// takes it does not register; v1.8.0 leaves it pending for good. So a
// workflow name stays registered once released.
func (w *Worker) AddCleanup(name string, batch Batch, every Interval) error {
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
// and adds the worker's own cleanups and those of s that are set. It
// returns DBOS's error saving a schedule.
func (w *Worker) registerCleanup(s Services) error {
	dbos.RegisterWorkflow(w.ctx, w.runCleanup, dbos.WithWorkflowName(cleanupWorkflow))

	// Hourly, for their number: the two schedules that fire each minute
	// finish 2,880 runs a day alone, and one run deletes at most 100,000.
	if err := w.AddCleanup("succeeded-workflow-runs", newWorkflowRuns(w.ctx, succeeded, succeededKept).DeleteExpired, Hourly); err != nil {
		return err
	}
	if err := w.AddCleanup("failed-workflow-runs", newWorkflowRuns(w.ctx, failed, failedKept).DeleteExpired, Hourly); err != nil {
		return err
	}

	features := []struct {
		name  string
		rows  expired
		every Interval
	}{
		// Hourly: the row holds the address of someone who is not a
		// member.
		{"registration-links", s.RegistrationCleanup, Hourly},
		// Hourly: the row holds the address prefix of whoever asked, who
		// may not be a member.
		{"password-reset-attempts", s.PasswordResetAttemptCleanup, Hourly},
		// Daily: the row holds the member's own address, and redeeming
		// refuses an expired link whether or not it is still there.
		{"email-verification-links", s.EmailVerificationCleanup, Daily},
		{"password-reset-links", s.PasswordResetCleanup, Daily},
		// Daily: the row holds no address, and the start limit counts by
		// time, not by rows.
		{"connect-states", s.ConnectStateCleanup, Daily},
		// Daily: each run lists the whole content store.
		{"unused-message-content", s.MessageContentCleanup, Daily},
	}
	for _, f := range features {
		if f.rows == nil {
			continue
		}
		if err := w.AddCleanup(f.name, f.rows.DeleteExpired, f.every); err != nil {
			return err
		}
	}
	return nil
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
