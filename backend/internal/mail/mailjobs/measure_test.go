package mailjobs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// savedRun is a job's run as DBOS keeps it in its table.
type savedRun struct {
	Name, Queue, Schedule, Partition string // empty for none
	Status                           dbos.WorkflowStatusType
	Created, Began, Completed        time.Time // zero for not yet
}

// saveRuns puts runs in DBOS's table, where no worker of the test's looks.
func saveRuns(t *testing.T, conn *pgx.Conn, runs ...savedRun) {
	t.Helper()
	instant := func(at time.Time) *int64 {
		if at.IsZero() {
			return nil
		}
		return new(at.UnixMilli())
	}
	for _, run := range runs {
		_, err := conn.Exec(t.Context(), `
			INSERT INTO dbos.workflow_status
				(workflow_uuid, name, queue_name, schedule_name, queue_partition_key, status, created_at, started_at_epoch_ms, completed_at)
			VALUES (gen_random_uuid(), $1, nullif($2, ''), nullif($3, ''), nullif($4, ''), $5, $6, $7, $8)`,
			run.Name, run.Queue, run.Schedule, run.Partition, run.Status, instant(run.Created), instant(run.Began), instant(run.Completed))
		require.NoError(t, err)
	}
}

// answerOf returns what the query in the file name of measure/ answers, with
// args as its parameters, as measure/run.sh and measure/rebuild.sh ask it.
func answerOf(t *testing.T, conn *pgx.Conn, name string, args ...any) string {
	t.Helper()
	// From this source file's path, as deployimage finds compose.yaml.
	_, file, _, _ := runtime.Caller(0)
	query, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "measure", name))
	require.NoError(t, err)
	var answer string
	require.NoError(t, conn.QueryRow(t.Context(), string(query), args...).Scan(&answer))
	return answer
}

// A measuring run starts only on an index no job still writes to, and that
// each seeded member's own rebuild made since the mail was last written: a
// search of an older index is fast and finds other mail.
func TestMeasureIndex(t *testing.T) {
	written := time.Date(2026, 1, 7, 1, 0, 0, 0, time.UTC)
	before, after := written.Add(-time.Hour), written.Add(time.Hour)
	const first, second = "2", "3" // The members' IDs, after the administrator's.
	rebuilt := func(member string, began time.Time) savedRun {
		return savedRun{
			Name: searchMemberRebuildWorkflow, Queue: searchQueue, Partition: member, Status: dbos.WorkflowStatusSuccess,
			Created: before, Began: began, Completed: began.Add(time.Minute),
		}
	}
	both := []savedRun{rebuilt(first, after), rebuilt(second, after)}
	waiting := func(name, queue, schedule string) savedRun {
		return savedRun{Name: name, Queue: queue, Schedule: schedule, Status: dbos.WorkflowStatusEnqueued, Created: after}
	}
	failed := rebuilt(second, after)
	failed.Status = dbos.WorkflowStatusError
	running := rebuilt(second, after)
	running.Status, running.Completed = dbos.WorkflowStatusPending, time.Time{}
	removed := savedRun{Name: searchAccountRemovalWorkflow, Queue: searchQueue, Partition: first, Status: dbos.WorkflowStatusError, Created: after, Began: after, Completed: after}
	everyone := savedRun{Name: searchRebuildWorkflow, Queue: searchRebuildQueue, Status: dbos.WorkflowStatusSuccess, Created: after, Began: after, Completed: after}

	for name, c := range map[string]struct {
		runs []savedRun
		want string
	}{
		"each member's rebuild since is ready":              {both, `{"writing": 0, "stale": 0}`},
		"no rebuild is stale":                               {nil, `{"writing": 0, "stale": 2}`},
		"a rebuild of nobody is stale":                      {[]savedRun{everyone}, `{"writing": 0, "stale": 2}`},
		"one member's rebuild is stale for the other":       {both[:1], `{"writing": 0, "stale": 1}`},
		"a rebuild begun before the mail changed is stale":  {[]savedRun{both[0], rebuilt(second, written.Add(-time.Second))}, `{"writing": 0, "stale": 1}`},
		"a rebuild that failed is stale":                    {[]savedRun{both[0], failed}, `{"writing": 0, "stale": 1}`},
		"a rebuild that runs is stale and still writes":     {[]savedRun{both[0], running}, `{"writing": 1, "stale": 1}`},
		"mail that waits for the index still writes":        {append(both[:2:2], waiting(searchIndexingWorkflow, searchQueue, "")), `{"writing": 1, "stale": 0}`},
		"any later job of the index's queue still writes":   {append(both[:2:2], waiting("amplop.later", searchQueue, "")), `{"writing": 1, "stale": 0}`},
		"a rebuild that an operator asked for still writes": {append(both[:2:2], waiting(searchRebuildWorkflow, searchRebuildQueue, "")), `{"writing": 1, "stale": 0}`},
		// DBOS starts a schedule's runs on a queue of its own.
		"the nightly rebuild still writes": {append(both[:2:2], waiting(searchRebuildScheduleWorkflow, "_dbos_internal_queue", searchRebuildSchedule)), `{"writing": 1, "stale": 0}`},
		"other jobs write nothing":         {append(both[:2:2], waiting(syncWorkflow, googleQueue, ""), waiting(syncScheduleWorkflow, "_dbos_internal_queue", syncSchedule)), `{"writing": 0, "stale": 0}`},
		"a job that failed writes no more": {append(both[:2:2], removed), `{"writing": 0, "stale": 0}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Given two seeded members and what DBOS saved.
			_, conn, _ := clientStack(t)
			_, err := conn.Exec(t.Context(), `INSERT INTO users (email, password_hash, role, created_at)
				VALUES ('member1@amplop.example', 'unused', 'member', now()), ('member2@amplop.example', 'unused', 'member', now())`)
			require.NoError(t, err)
			saveRuns(t, conn, c.runs...)

			// When the run asks whether the index is ready.
			answer := answerOf(t, conn, "index.sql", written, `["member1@amplop.example", "member2@amplop.example"]`)

			// Then
			require.JSONEq(t, c.want, answer)
		})
	}
}

// What a record says of the jobs is of the load: how far search was behind,
// whether mail synced in each minute, the jobs that ended in an error while
// it ran, and the nightly work beside it. The sweep is the last one that
// could check all of the mail.
func TestMeasureJobs(t *testing.T) {
	const sweepSchedule = "amplop.cleanup." + unusedContentCleanup // As dbosutil's AddCleanup names it.
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 1, day, hour, minute, 0, 0, time.UTC) }
	ended := func(name, schedule string, status dbos.WorkflowStatusType, created time.Time, took time.Duration) savedRun {
		began := created.Add(time.Second)
		return savedRun{Name: name, Schedule: schedule, Status: status, Created: created, Began: began, Completed: began.Add(took)}
	}
	runs := []savedRun{
		ended("amplop.cleanup", sweepSchedule, dbos.WorkflowStatusSuccess, at(8, 2, 0), 41200*time.Millisecond),
		ended("amplop.cleanup", sweepSchedule, dbos.WorkflowStatusSuccess, at(9, 2, 0), 50500*time.Millisecond),
		ended("amplop.cleanup", sweepSchedule, dbos.WorkflowStatusError, at(10, 2, 0), 5*time.Second),
		{Name: searchRebuildScheduleWorkflow, Schedule: searchRebuildSchedule, Status: dbos.WorkflowStatusPending, Created: at(10, 3, 0), Began: at(10, 3, 0)},
		// Saved before the load of 08:00, and failed while it ran.
		ended(messageBodiesWorkflow, "", dbos.WorkflowStatusError, at(10, 7, 59), 2*time.Minute),
		ended(syncWorkflow, "", dbos.WorkflowStatusError, at(10, 8, 5), time.Second),
		ended(accountRemovalWorkflow, "", dbos.WorkflowStatusMaxRecoveryAttemptsExceeded, at(10, 8, 6), time.Second),
		ended(syncScheduleWorkflow, syncSchedule, dbos.WorkflowStatusSuccess, at(10, 8, 7), time.Second),
	}

	for name, c := range map[string]struct {
		started, written, created time.Time
		seconds                   int
		earlier                   int        // how many seconds before their usual time all changes came
		beside                    []savedRun // more runs than those of every row
		want                      string
	}{
		// The sweep that failed is none to report, and it failed before.
		"a load with failed jobs after a sweep": {
			started: at(10, 8, 0), written: at(7, 1, 0), created: at(8, 12, 0), seconds: 120, want: `{
				"syncing": 1, "changes": 40, "waiting": 2, "lag": 38, "slowest": 110,
				"failed": "amplop.account-removal, amplop.message-bodies, amplop.sync", "nightly": "amplop.search-rebuild.nightly",
				"sweep": {"began": "2026-01-09 02:00", "seconds": 50.5, "earlier": false}}`,
		},
		"a load beside a sweep that fails, with none 24 hours after the mail": {
			started: at(10, 2, 0).Add(3 * time.Second), written: at(8, 12, 0), created: at(8, 12, 0), seconds: 120, want: `{
				"syncing": 1, "changes": 40, "waiting": 2, "lag": 38, "slowest": 110,
				"failed": "amplop.account-removal, amplop.cleanup, amplop.message-bodies, amplop.sync",
				"nightly": "amplop.cleanup.unused-message-content, amplop.search-rebuild.nightly", "sweep": null}`,
		},
		"a load after every failed job, on a container made after the sweep": {
			started: at(10, 9, 0), written: at(7, 12, 0), created: at(9, 12, 0), seconds: 120, want: `{
				"syncing": 1, "changes": 40, "waiting": 2, "lag": 38, "slowest": 110,
				"failed": null, "nightly": "amplop.search-rebuild.nightly",
				"sweep": {"began": "2026-01-09 02:00", "seconds": 50.5, "earlier": true}}`,
		},
		// The fourth minute from now, before the first change.
		"a load with no mail synced in its first minute": {
			started: at(10, 9, 0), written: at(7, 12, 0), created: at(9, 12, 0), seconds: 240, want: `{
				"syncing": 0, "changes": 41, "waiting": 3, "lag": 100, "slowest": 130,
				"failed": null, "nightly": "amplop.search-rebuild.nightly",
				"sweep": {"began": "2026-01-09 02:00", "seconds": 50.5, "earlier": true}}`,
		},
		"a load with no mail synced in its last minute": {
			started: at(10, 9, 0), written: at(7, 12, 0), created: at(9, 12, 0), seconds: 180, earlier: 60, want: `{
				"syncing": 0, "changes": 40, "waiting": 2, "lag": 38, "slowest": 170,
				"failed": null, "nightly": "amplop.search-rebuild.nightly",
				"sweep": {"began": "2026-01-09 02:00", "seconds": 50.5, "earlier": true}}`,
		},
		"a load of under a minute": {
			started: at(10, 9, 0), written: at(7, 12, 0), created: at(9, 12, 0), seconds: 55, want: `{
				"syncing": 2, "changes": 38, "waiting": 0, "lag": 37, "slowest": 38,
				"failed": null, "nightly": "amplop.search-rebuild.nightly",
				"sweep": {"began": "2026-01-09 02:00", "seconds": 50.5, "earlier": true}}`,
		},
		"a load beside a sweep still under way": {
			started: at(10, 9, 0), written: at(7, 12, 0), created: at(8, 12, 0), seconds: 120,
			beside: []savedRun{{Name: "amplop.cleanup", Schedule: sweepSchedule, Status: dbos.WorkflowStatusPending, Created: at(11, 2, 0), Began: at(11, 2, 0)}},
			want: `{
				"syncing": 1, "changes": 40, "waiting": 2, "lag": 38, "slowest": 110,
				"failed": null, "nightly": "amplop.cleanup.unused-message-content, amplop.search-rebuild.nightly",
				"sweep": {"began": "2026-01-09 02:00", "seconds": 50.5, "earlier": false}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Given those runs, and the changes of mail that wait for the index:
			// in the last minute 38 of two members, which waited 1 to 38
			// seconds, in the minute before two of one member that still wait,
			// and one more before those, or all of them earlier. One transaction
			// holds them and the question, so that now() is the same for both.
			_, conn, _ := clientStack(t)
			saveRuns(t, conn, runs...)
			saveRuns(t, conn, c.beside...)
			_, err := conn.Exec(t.Context(), "BEGIN")
			require.NoError(t, err)
			_, err = conn.Exec(t.Context(), `
				INSERT INTO dbos.workflow_status (workflow_uuid, name, queue_name, queue_partition_key, status, created_at, completed_at)
				SELECT gen_random_uuid(), $1, $2, member, 'SUCCESS',
					extract(epoch FROM now() - make_interval(secs => $3 + ago)) * 1000, extract(epoch FROM now() - make_interval(secs => $3 + ago - waited)) * 1000
				FROM (
					SELECT CASE n WHEN 38 THEN '2' ELSE '1' END, 50, n FROM generate_series(1, 38) AS n
					UNION ALL VALUES ('1', 100, NULL::int), ('1', 110, NULL), ('1', 130, NULL)
				) AS change (member, ago, waited)`, searchIndexingWorkflow, searchQueue, c.earlier)
			require.NoError(t, err)

			// When the run asks what the jobs did.
			answer := answerOf(t, conn, "jobs.sql", c.started, c.seconds, c.written, c.created)

			// Then
			require.JSONEq(t, c.want, answer)
		})
	}
}

// A rebuild's record is of the run that measure/rebuild.sh asked for: whether
// it still goes on, how it ended, and how long it took from when it was
// queued. Every other job that writes to the index, e.g. the nightly rebuild
// or new mail's indexing, is named, only when it ran beside that one.
func TestMeasureRebuild(t *testing.T) {
	started := time.Date(2026, 1, 10, 9, 0, 0, 250_000_000, time.UTC)
	after := func(seconds int) time.Time { return started.Add(time.Duration(seconds) * time.Second) }
	asked := func(created, completed time.Time, status dbos.WorkflowStatusType) savedRun {
		return savedRun{Name: searchRebuildWorkflow, Queue: searchRebuildQueue, Status: status, Created: created, Began: created, Completed: completed}
	}
	nightly := func(created, completed time.Time) savedRun {
		run := asked(created, completed, dbos.WorkflowStatusSuccess)
		// DBOS starts a schedule's runs on a queue of its own.
		run.Name, run.Schedule, run.Queue = searchRebuildScheduleWorkflow, searchRebuildSchedule, "_dbos_internal_queue"
		return run
	}
	job := func(name, queue string) savedRun {
		return savedRun{Name: name, Queue: queue, Partition: "2", Status: dbos.WorkflowStatusSuccess, Created: after(1), Began: after(1), Completed: after(5)}
	}
	var never time.Time
	ours := asked(started, after(1760), dbos.WorkflowStatusSuccess)
	running := asked(after(1), never, dbos.WorkflowStatusPending)
	resumed := asked(after(1), after(8001), dbos.WorkflowStatusSuccess)
	resumed.Began = after(7000)

	for name, c := range map[string]struct {
		runs []savedRun
		want string // what the answer has as its run
	}{
		"none was queued":                                {nil, `null`},
		"one from before is not the one asked for":       {[]savedRun{asked(started.Add(-time.Millisecond), after(5), dbos.WorkflowStatusSuccess)}, `null`},
		"the nightly one is not the one asked for":       {[]savedRun{nightly(after(1), after(5))}, `null`},
		"it waits for its turn":                          {[]savedRun{asked(after(1), never, dbos.WorkflowStatusEnqueued)}, `{"running": true, "status": "ENQUEUED", "seconds": null, "beside": null}`},
		"it runs":                                        {[]savedRun{running}, `{"running": true, "status": "PENDING", "seconds": null, "beside": null}`},
		"it succeeded":                                   {[]savedRun{ours}, `{"running": false, "status": "SUCCESS", "seconds": 1760, "beside": null}`},
		"it failed, in whole seconds":                    {[]savedRun{asked(after(1), after(61).Add(400*time.Millisecond), dbos.WorkflowStatusError)}, `{"running": false, "status": "ERROR", "seconds": 60, "beside": null}`},
		"amplop restarted during it, and it began again": {[]savedRun{resumed}, `{"running": false, "status": "SUCCESS", "seconds": 8000, "beside": null}`},
		"the nightly one began during it":                {[]savedRun{ours, nightly(after(1700), after(3000))}, `{"running": false, "status": "SUCCESS", "seconds": 1760, "beside": "amplop.search-rebuild.nightly"}`},
		"the nightly one still runs beside it":           {[]savedRun{running, nightly(after(60), never)}, `{"running": true, "status": "PENDING", "seconds": null, "beside": "amplop.search-rebuild.nightly"}`},
		"a second one was asked for during it":           {[]savedRun{asked(after(60), after(1800), dbos.WorkflowStatusSuccess), ours}, `{"running": false, "status": "SUCCESS", "seconds": 1760, "beside": "amplop.search-rebuild"}`},
		"its own members' rebuilds are not beside it":    {[]savedRun{ours, job(searchMemberRebuildWorkflow, searchQueue)}, `{"running": false, "status": "SUCCESS", "seconds": 1760, "beside": null}`},
		"new mail was indexed during it, twice":          {[]savedRun{ours, job(searchIndexingWorkflow, searchQueue), job(searchIndexingWorkflow, searchQueue)}, `{"running": false, "status": "SUCCESS", "seconds": 1760, "beside": "amplop.search-indexing"}`},
		"a later job of the index's queue ran during it": {[]savedRun{ours, job("amplop.later", searchQueue)}, `{"running": false, "status": "SUCCESS", "seconds": 1760, "beside": "amplop.later"}`},
		"other jobs during it wrote nothing":             {[]savedRun{ours, job(syncWorkflow, googleQueue)}, `{"running": false, "status": "SUCCESS", "seconds": 1760, "beside": null}`},
		"others ended before it and began after it":      {[]savedRun{nightly(after(-900), after(-60)), ours, asked(after(1761), after(1800), dbos.WorkflowStatusSuccess)}, `{"running": false, "status": "SUCCESS", "seconds": 1760, "beside": null}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Given what DBOS saved.
			_, conn, _ := clientStack(t)
			saveRuns(t, conn, c.runs...)

			// When the script asks about the rebuild since it started.
			answer := answerOf(t, conn, "rebuild.sql", started)

			// Then
			var got struct {
				Run json.RawMessage `json:"run"`
			}
			require.NoError(t, json.Unmarshal([]byte(answer), &got))
			require.JSONEq(t, c.want, string(got.Run))
		})
	}
}

// The time the script gives back as the rebuild's start is the database's,
// which dates every run, in a form Meilisearch takes too: RFC 3339, in UTC.
func TestMeasureRebuildClock(t *testing.T) {
	// Given a rebuild that has ended, and the time in a session of another
	// time zone.
	_, conn, _ := clientStack(t)
	ended := time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC)
	saveRuns(t, conn, savedRun{Name: searchRebuildWorkflow, Queue: searchRebuildQueue, Status: dbos.WorkflowStatusSuccess, Created: ended, Completed: ended})
	_, err := conn.Exec(t.Context(), "SET TIME ZONE 'Asia/Jakarta'")
	require.NoError(t, err)
	var before, after time.Time
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT clock_timestamp()").Scan(&before))

	// When the script asks for the time alone.
	answer := answerOf(t, conn, "rebuild.sql", pgtype.Timestamptz{InfinityModifier: pgtype.Infinity, Valid: true})

	// Then
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT clock_timestamp()").Scan(&after))
	var got struct {
		Now time.Time       `json:"now"`
		Run json.RawMessage `json:"run"`
	}
	require.NoError(t, json.Unmarshal([]byte(answer), &got))
	require.JSONEq(t, `null`, string(got.Run))
	require.Contains(t, answer, `Z"`)
	require.WithinRange(t, got.Now, before.Truncate(time.Millisecond), after)
}
