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
//
// DESIGN: DBOS gets a pool the kit opens, never an address: the password
// is set on the pool's settings, apart from the address, so DBOS, which
// prints the address it reads, has no text that holds it.
package dbosutil

import (
	"time"

	"amplop/internal/infra/postgres"
)

const (
	// AppName labels DBOS's recorded workflows, and names the application
	// that owns amplop's schedules and queues: a DBOS client of amplop's
	// work, e.g. a test's, opens with it.
	AppName = postgres.DBOSAppName

	// applicationVersion is the version DBOS records on each workflow. A
	// worker resumes only workflows of its own version.
	//
	// DESIGN: DBOS's default is a hash of the binary, so each release would
	// leave the previous release's unfinished workflows behind. One fixed
	// version lets a new release resume them, so a workflow and its inputs
	// must stay readable by the next release. backend/README.md, "Scaling",
	// says what a change of a workflow's steps needs.
	applicationVersion = "1"

	// stageTimeout bounds each stage of DBOS's shutdown, e.g. waiting for
	// running workflows to unwind.
	stageTimeout = 3 * time.Second

	// shutdownBudget bounds DBOS's part of [Worker.Shutdown], which runs while
	// requests drain. When the database does not answer, closing the pool after
	// it can take 15 s more for a query that was cut off (pgx v5.13.0,
	// pgconn/pgconn.go, asyncClose), and over a minute for a connection pgx was
	// checking (pgxpool/pool.go, Acquire).
	shutdownBudget = 7 * time.Second
)
