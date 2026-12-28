package dbosutil

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
)

// expiredRows answers DeleteExpired with batches, one per call, then with
// an empty batch. It counts its calls.
type expiredRows struct {
	batches []int
	more    bool // every batch reports more, e.g. rows that never run out
	err     error
	calls   int
}

func (e *expiredRows) DeleteExpired(context.Context) (int, bool, error) {
	e.calls++
	if e.err != nil {
		return 0, false, e.err
	}
	if e.calls > len(e.batches) {
		return 0, e.more, nil
	}
	return e.batches[e.calls-1], e.calls < len(e.batches) || e.more, nil
}

// cleanupWorker launches a worker on url with a cleanup of each of rows by
// name, hourly, with its schedules paused so only [triggerCleanup] runs a
// cleanup, shuts it down when the test ends, and returns it.
func cleanupWorker(t *testing.T, url string, rows map[string]*expiredRows) *Worker {
	t.Helper()

	// A run firing on its own during a test would race with triggerCleanup.
	worker, err := NewWorker(t.Context(), databaseSettings(url), "amplop test", "worker", Settings{QueuePoll: time.Second, PauseSchedules: true}, discard)
	require.NoError(t, err)
	for name, r := range rows {
		require.NoError(t, worker.AddCleanup(name, r.DeleteExpired, Hourly))
	}
	require.NoError(t, worker.Launch())
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })
	return worker
}

// triggerCleanup runs the schedule of the cleanup name now and returns how
// many rows it deleted, and its error.
func triggerCleanup(t *testing.T, worker *Worker, name string) (int, error) {
	t.Helper()

	handle, err := dbos.TriggerSchedule[int](worker.ctx, cleanupWorkflow+"."+name)
	require.NoError(t, err)
	return handle.GetResult(dbos.WithHandleTimeout(wait))
}

// A cleanup's schedule is named for it and starts amplop.cleanup, every
// hour on the hour or every day at 02:00, in UTC.
func TestCleanupSchedule(t *testing.T) {
	worker, err := NewWorker(t.Context(), databaseSettings(postgrestest.Migrated(t)), "amplop test", "worker", DefaultSettings(), discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })
	rows := &expiredRows{}
	require.NoError(t, worker.AddCleanup("rows-hourly", rows.DeleteExpired, Hourly))
	require.NoError(t, worker.AddCleanup("rows-daily", rows.DeleteExpired, Daily))

	crons := map[string]string{}
	for _, name := range []string{"amplop.cleanup.rows-hourly", "amplop.cleanup.rows-daily"} {
		schedule, err := dbos.GetSchedule(worker.ctx, name)
		require.NoError(t, err)
		assert.Equal(t, "UTC", schedule.CronTimezone, name)
		assert.Equal(t, cleanupWorkflow, schedule.WorkflowName, name)
		crons[name] = schedule.Schedule
	}

	assert.Equal(t, map[string]string{
		"amplop.cleanup.rows-hourly": "0 0 * * * *",
		"amplop.cleanup.rows-daily":  "0 0 2 * * *",
	}, crons)
}

// What a cleanup saves, compared with literal text: a schedule's context, a
// step's name and a step's result. A schedule or a run an older build saved
// is read back in this form. TestCleanupSchedule holds the workflow's name,
// and the server's TestSchedulesPaused the name of each cleanup amplop has.
// The server's TestMountJobs lists the workflow as held here.
func TestCleanupSavedShapes(t *testing.T) {
	// Given a cleanup with rows for two steps.
	rows := &expiredRows{batches: []int{3, 1}}
	worker := cleanupWorker(t, postgrestest.Migrated(t), map[string]*expiredRows{"stale-rows": rows})

	// When its schedule runs it.
	handle, err := dbos.TriggerSchedule[int](worker.ctx, "amplop.cleanup.stale-rows")
	require.NoError(t, err)
	_, err = handle.GetResult(dbos.WithHandleTimeout(wait))
	require.NoError(t, err)

	// Then DBOS saved the schedule's context and each step's name as an
	// older build did.
	schedule, err := dbos.GetSchedule(worker.ctx, "amplop.cleanup.stale-rows")
	require.NoError(t, err)
	assert.JSONEq(t, `{"cleanup":"stale-rows"}`, string(schedule.Context),
		"a saved schedule's context no longer names its cleanup")
	steps, err := dbos.GetWorkflowSteps(worker.ctx, handle.GetWorkflowID())
	require.NoError(t, err)
	require.Len(t, steps, 2)
	for _, step := range steps {
		assert.Equal(t, "delete expired stale-rows", step.StepName,
			"a run an older build started fails on a step whose name differs from the one it recorded")
	}

	// The result is compared from its Go type: DBOS documents no form for
	// the one it returns.
	result, err := json.Marshal(cleanupStep{Deleted: 3, More: true})
	require.NoError(t, err)
	assert.JSONEq(t, `{"Deleted":3,"More":true}`, string(result),
		"a step an older build recorded no longer reads back")
}

// A run deletes batches until one reports no more, and stops after
// [maxCleanupBatches] for rows that never run out.
func TestCleanupBatches(t *testing.T) {
	links := &expiredRows{batches: []int{3, 3, 1}}
	endless := &expiredRows{batches: []int{1}, more: true}
	worker := cleanupWorker(t, postgrestest.Migrated(t), map[string]*expiredRows{"links": links, "endless": endless})

	deletedLinks, err := triggerCleanup(t, worker, "links")
	require.NoError(t, err)
	deletedEndless, err := triggerCleanup(t, worker, "endless")
	require.NoError(t, err)

	assert.Equal(t, 7, deletedLinks)
	assert.Equal(t, 1, deletedEndless)
	assert.Equal(t, 3, links.calls)
	assert.Equal(t, maxCleanupBatches, endless.calls)
}

// A cleanup that fails ends its own run in error, naming it.
func TestCleanupError(t *testing.T) {
	broken := &expiredRows{err: errors.New("connection lost")}
	worker := cleanupWorker(t, postgrestest.Migrated(t), map[string]*expiredRows{"broken-rows": broken})

	_, err := triggerCleanup(t, worker, "broken-rows")

	require.ErrorContains(t, err, "delete expired broken-rows")
	require.ErrorContains(t, err, "connection lost")
}

// A run deletes DBOS's records of runs that succeeded at least 7 days ago
// and of runs that failed at least 30 days ago, steps included, and never
// a run that has not finished, however old.
func TestCleanupWorkflowRuns(t *testing.T) {
	// Given finished cleanup runs, aged and relabelled to cover each side of
	// both cutoffs, and one pending.
	day := 24 * time.Hour
	runs := []agedRun{
		{"SUCCESS", 8 * day},                         // goes
		{"SUCCESS", 6 * day},                         // stays
		{"ERROR", 31 * day},                          // goes
		{"ERROR", 8 * day},                           // stays
		{"CANCELLED", 31 * day},                      // goes
		{"MAX_RECOVERY_ATTEMPTS_EXCEEDED", 31 * day}, // goes
		{"PENDING", 90 * day},                        // stays: not finished
		{"ENQUEUED", 90 * day},                       // stays: not started
		{"DELAYED", 90 * day},                        // stays: not started
	}
	gone := []int{0, 2, 4, 5}
	kept := []int{1, 3, 6, 7, 8}
	url := postgrestest.Migrated(t)
	worker := cleanupWorker(t, url, nil)
	for range runs {
		_, err := triggerCleanup(t, worker, "succeeded-workflow-runs")
		require.NoError(t, err)
	}
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	ids := workflowIDs(t, conn)
	require.Len(t, ids, len(runs))
	ageRuns(t, conn, ids, runs)
	for i, n := range stepCounts(t, conn, ids) {
		require.Positive(t, n, "run %d has steps to delete or keep", i)
	}

	// When both cleanups run.
	succeededDeleted, err := triggerCleanup(t, worker, "succeeded-workflow-runs")
	require.NoError(t, err)
	failedDeleted, err := triggerCleanup(t, worker, "failed-workflow-runs")
	require.NoError(t, err)

	// Then only the runs past their cutoff are gone, with their steps, and
	// the rest keep theirs; the runs that deleted them come last.
	assert.Equal(t, 1, succeededDeleted)
	assert.Equal(t, 3, failedDeleted)
	var keptIDs []string
	for _, i := range kept {
		keptIDs = append(keptIDs, ids[i])
	}
	assert.Equal(t, keptIDs, workflowIDs(t, conn)[:len(kept)])
	steps := stepCounts(t, conn, ids)
	for _, i := range gone {
		assert.Zero(t, steps[i], "run %d", i)
	}
	for _, i := range kept {
		assert.Positive(t, steps[i], "run %d", i)
	}
}

// A run finished exactly its window ago is deleted; one finished a
// millisecond later is kept.
func TestCleanupWorkflowRunsCutoff(t *testing.T) {
	// Given two runs that succeeded at the cutoff and just after it.
	url := postgrestest.Migrated(t)
	worker := cleanupWorker(t, url, nil)
	for range 2 {
		_, err := triggerCleanup(t, worker, "succeeded-workflow-runs")
		require.NoError(t, err)
	}
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	ids := workflowIDs(t, conn)
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-succeededKept).UnixMilli()
	for i, completedAt := range []int64{cutoff, cutoff + 1} {
		_, err := conn.Exec(t.Context(), "UPDATE dbos.workflow_status SET completed_at = $1 WHERE workflow_uuid = $2", completedAt, ids[i])
		require.NoError(t, err)
	}
	runs := newWorkflowRuns(worker.ctx, succeeded, succeededKept)
	runs.now = func() time.Time { return now }

	// When it deletes.
	deleted, more, err := runs.DeleteExpired(t.Context())
	require.NoError(t, err)

	// Then only the run at the cutoff goes.
	assert.Equal(t, 1, deleted)
	assert.False(t, more)
	assert.Equal(t, []string{ids[1]}, workflowIDs(t, conn))
}

// stepCounts returns how many steps DBOS keeps for each of ids, in order.
func stepCounts(t *testing.T, conn *pgx.Conn, ids []string) []int {
	t.Helper()

	counts := make([]int, len(ids))
	for i, id := range ids {
		require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM dbos.operation_outputs WHERE workflow_uuid = $1", id).Scan(&counts[i]))
	}
	return counts
}

// One call deletes up to a batch of runs, and reports more only when it
// deleted a full batch.
func TestCleanupWorkflowRunsBatches(t *testing.T) {
	// Given three runs that succeeded 8 days ago.
	url := postgrestest.Migrated(t)
	worker := cleanupWorker(t, url, nil)
	for range 3 {
		_, err := triggerCleanup(t, worker, "succeeded-workflow-runs")
		require.NoError(t, err)
	}
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	_, err = conn.Exec(t.Context(), "UPDATE dbos.workflow_status SET completed_at = $1", microtime.Now().Add(-8*24*time.Hour).UnixMilli())
	require.NoError(t, err)
	runs := newWorkflowRuns(worker.ctx, succeeded, succeededKept)
	runs.batch = 2

	// When it deletes batch after batch.
	type batch struct {
		deleted int
		more    bool
	}
	var batches []batch
	for range 3 {
		deleted, more, err := runs.DeleteExpired(t.Context())
		require.NoError(t, err)
		batches = append(batches, batch{deleted, more})
	}

	// Then a full batch reports more, a short one and an empty one none.
	assert.Equal(t, []batch{{2, true}, {1, false}, {0, false}}, batches)
}

// agedRun is a status and how long ago a run finished with it.
type agedRun struct {
	status string
	age    time.Duration
}

// ageRuns gives the run with each of ids the status and finish time of the
// run at the same index. An enqueued or delayed run moves to a queue no
// worker polls, so the test's worker does not run it again.
func ageRuns(t *testing.T, conn *pgx.Conn, ids []string, runs []agedRun) {
	t.Helper()

	for i, run := range runs {
		_, err := conn.Exec(t.Context(), `UPDATE dbos.workflow_status SET status = $1, completed_at = $2,
			queue_name = CASE WHEN $1 IN ('ENQUEUED', 'DELAYED') THEN 'amplop.test-unpolled' ELSE queue_name END
			WHERE workflow_uuid = $3`,
			run.status, microtime.Now().Add(-run.age).UnixMilli(), ids[i])
		require.NoError(t, err)
	}
}

// workflowIDs lists the IDs of every run in DBOS's tables, oldest first.
func workflowIDs(t *testing.T, conn *pgx.Conn) []string {
	t.Helper()

	rows, err := conn.Query(t.Context(), "SELECT workflow_uuid FROM dbos.workflow_status ORDER BY created_at, workflow_uuid")
	require.NoError(t, err)
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return ids
}

// A run naming a cleanup this worker does not have, e.g. one a newer
// release added, taken during an upgrade, ends in an error naming it.
func TestCleanupUnknown(t *testing.T) {
	// Given a schedule a newer release saved for a cleanup of its own.
	worker := cleanupWorker(t, postgrestest.Migrated(t), nil)
	require.NoError(t, dbos.ApplySchedules(worker.ctx, []dbos.ScheduleSpec{{
		ScheduleName: "amplop.cleanup.newer-rows",
		Schedule:     cleanupCrons[Daily],
		CronTimezone: "UTC",
		WorkflowName: cleanupWorkflow,
		Context:      scheduledCleanup{Cleanup: "newer-rows"},
	}}))
	require.NoError(t, dbos.PauseSchedule(worker.ctx, "amplop.cleanup.newer-rows"))

	// When this worker runs it.
	_, err := triggerCleanup(t, worker, "newer-rows")

	// Then the run fails, naming the cleanup.
	require.ErrorContains(t, err, errUnknownCleanup.Error())
	require.ErrorContains(t, err, "newer-rows")
}
