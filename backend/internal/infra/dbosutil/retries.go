package dbosutil

import (
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// Retries is how DBOS retries a step that returns an error: up to Attempts
// more times, waiting first Base, then twice as long each time, at most
// Ceiling. DBOS varies each wait by up to 5% either way.
type Retries struct {
	Attempts int
	Base     time.Duration
	Ceiling  time.Duration
}

// Wait returns how long to wait after try n, counted from 0, before the
// next: Base, then twice as long each time, at most Ceiling. It is r's
// schedule without DBOS's variation, for a step that retries itself.
func (r Retries) Wait(n int) time.Duration {
	d := r.Base
	for range n {
		d = min(2*d, r.Ceiling)
	}
	return d
}

// Options returns r as DBOS step options.
func (r Retries) Options() []dbos.StepOption {
	return []dbos.StepOption{
		dbos.WithStepMaxRetries(r.Attempts),
		dbos.WithStepBaseInterval(r.Base),
		dbos.WithStepBackoffFactor(2),
		dbos.WithStepMaxInterval(r.Ceiling),
	}
}

// NOTE: DBOS counts a step's retries, and sleeps between them, in memory. A
// worker restarted during them runs the step again with a fresh count, so
// every policy holds for each run of a worker, not across restarts.
