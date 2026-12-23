package dbosutil

import (
	"context"
	"log/slog"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// Retries is how a step is retried, by DBOS ([Retries.Options]) or by itself
// ([Retry]): up to Attempts more times, waiting first Base, then twice as long
// each time, at most Ceiling. DBOS varies each wait by up to 5% either way.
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

// Retry calls try until it returns no error or r runs out, waiting between
// tries as [Retries.Wait] says. try returns an error only for a failure
// worth retrying, and a value, e.g. an outcome, for one that is not, which
// ends the tries. Retry logs each failed try that another follows to logger,
// as a warning with msg, the try's number, the number of tries, the wait and
// the error. It returns try's value once a try succeeds, the last try's
// error as it is once r runs out, or ctx's error once ctx ends. It is for a
// step that makes its own tries, inside one [dbos.RunAsStep] call that sets
// no retries of DBOS's.
//
// The count and the waits are in memory: when a worker stops during them,
// the next one runs the step again with a fresh count. The log can then show
// more tries for one run than r allows, and a stop can cut short the wait a
// line's retry_in names.
//
// DBOS logs a warning when it saves an error of a type it does not know, as
// the last try's can be, unless the run is saved as portable JSON
// ([dbos.WithEnqueuePortableWorkflow]).
func Retry[T any](ctx context.Context, r Retries, logger *slog.Logger, msg string, try func(context.Context) (T, error)) (T, error) {
	var zero T
	for n := 0; ; n++ {
		value, err := try(ctx)
		if err == nil {
			return value, nil
		}
		// A stopping worker's cancelled call is no failed try: the next
		// worker runs the step again.
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		if n == r.Attempts {
			return zero, err
		}
		wait := r.Wait(n)
		logger.WarnContext(ctx, msg, "try", n+1, "tries", r.Attempts+1, "retry_in", wait, "err", err)
		if err := pause(ctx, wait); err != nil {
			return zero, err
		}
	}
}

// pause waits for d, or returns ctx's error once ctx ends first.
func pause(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// NOTE: DBOS counts a step's retries, and sleeps between them, in memory. A
// worker restarted during them runs the step again with a fresh count, so
// every policy holds for each run of a worker, not across restarts.
