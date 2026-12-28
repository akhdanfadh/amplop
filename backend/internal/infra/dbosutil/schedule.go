package dbosutil

import (
	"errors"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// AddSchedule saves spec, and pauses it when [Settings.PauseSchedules] is
// set. A schedule saved before keeps its status, so one an operator
// paused stays paused. It returns an error once the worker has launched,
// and DBOS's error.
//
// NOTE: DBOS v1.11.0 also starts a run for each time the schedule missed,
// all at once and whatever [dbos.ScheduleSpec.AutomaticBackfill] says, which
// it does not document: those while the process was frozen, e.g. on a
// suspended machine, or that its clock was set forward past, though it can
// drop the ones over an hour old when PostgreSQL ran on meanwhile; up to an
// hour of them once PostgreSQL is back, or once this worker takes over from
// another; and those of the 30 seconds before a start. So a run must do no
// harm beside another of its kind. No test checks this on an upgrade.
func (w *Worker) AddSchedule(spec dbos.ScheduleSpec) error {
	if w.launched {
		return errLaunched
	}

	// DBOS documents that saving keeps an existing schedule's status.
	if err := dbos.ApplySchedules(w.ctx, []dbos.ScheduleSpec{spec}); err != nil {
		return err
	}
	if !w.settings.PauseSchedules {
		return nil
	}
	// No tick fires between the two calls: this worker has not launched,
	// and another worker with this setting paused the schedule already,
	// which saving it again keeps.
	return dbos.PauseSchedule(w.ctx, spec.ScheduleName)
}

// RemoveSchedule deletes the schedule name if an earlier start saved it,
// and returns DBOS's error.
func (w *Worker) RemoveSchedule(name string) error {
	// DBOS documents ErrScheduleNotFound for a missing schedule on a read,
	// and nothing for a delete, so the read decides.
	_, err := dbos.GetSchedule(w.ctx, name)
	if errors.Is(err, dbos.ErrScheduleNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return dbos.DeleteSchedule(w.ctx, name)
}
