// Package dbosutil is amplop's job kit: it opens DBOS on amplop's
// database, as the worker that runs jobs or as a client that saves them,
// and holds what every job shares: queues, schedules, cleanups, and
// retries. It names no feature: each area's jobs package registers its own
// jobs on a [Worker].
//
// DESIGN: The jobs packages call DBOS's own API, e.g.
// [dbos.RegisterWorkflow], [dbos.RunAsStep] and [dbos.Enqueue], on
// [Worker.Context], as the database packages call pgx on the pool
// postgres.Open returns. The kit holds only
// what needs one place: the application version, how queues are polled,
// paused schedules, and the cleanup workflow.
package dbosutil

import "time"

const (
	// AppName labels DBOS's database connections and recorded workflows,
	// and names the application that owns amplop's schedules and queues: a
	// DBOS client of amplop's work, e.g. a test's, opens with it.
	AppName = "amplop"

	// applicationVersion is the version DBOS records on each workflow. A
	// worker resumes only workflows of its own version.
	//
	// DESIGN: DBOS's default is a hash of the binary, so each release would
	// leave the previous release's unfinished workflows behind. One fixed
	// version lets a new release resume them, so a workflow and its inputs
	// must stay readable by the next release. A workflow whose steps change
	// must keep resuming old runs, e.g. with [dbos.Patch].
	applicationVersion = "1"

	// stageTimeout bounds each stage of DBOS's shutdown, e.g. waiting for
	// running workflows to unwind.
	stageTimeout = 3 * time.Second

	// shutdownBudget bounds all of [Worker.Shutdown]. With serve's 5-second
	// limit for the health listener it stays inside the worker's 15-second
	// stop grace period in deploy/compose.yaml.
	shutdownBudget = 7 * time.Second
)
