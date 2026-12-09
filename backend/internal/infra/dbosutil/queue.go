package dbosutil

import (
	"slices"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// noQueue is a name no queue has. A worker listens to it alone until a
// job listens to a queue of its own.
//
// NOTE: DBOS reads an empty listen set as every queue: "calling with no
// names clears the filter, restoring the default of listening to every
// queue" ([dbos.ListenQueues]).
const noQueue = "amplop.no-queue"

// AddQueue saves the queue name with options, polled as
// [Settings.QueuePoll] says, and resolves a queue saved before as
// onConflict says, e.g. [dbos.QueueConflictNeverUpdate] to keep limits an
// operator changed while DBOS runs. options set neither the poll nor the
// conflict policy. It returns an error once the worker has launched, and
// DBOS's error saving the queue.
//
// DESIGN: DBOS saves the poll with the queue's limits, so a queue that
// keeps its saved settings keeps its saved poll too.
func (w *Worker) AddQueue(name string, onConflict dbos.QueueConflictResolution, options ...dbos.QueueOption) error {
	if w.launched {
		return errLaunched
	}

	kit := []dbos.QueueOption{
		dbos.WithQueueBasePollingInterval(w.settings.QueuePoll),
		dbos.WithQueueOnConflict(onConflict),
	}
	_, err := dbos.RegisterQueue(w.ctx, name, append(kit, options...)...)
	return err
}

// Listen makes the worker take runs from queue too. A jobs package calls
// it right after it registers a workflow, with the queue the workflow's
// runs use, so a worker takes runs only from the queues whose workflows it
// runs. It returns an error once the worker has launched.
//
// NOTE: DBOS v1.10.0 claims a run before finding its workflow unregistered,
// and the run then waits for this executor, so a worker that registers
// the workflow could not take it. DBOS documents neither, and no test
// checks it on an upgrade.
func (w *Worker) Listen(queue string) error {
	if w.launched {
		return errLaunched
	}

	if !slices.Contains(w.listened, queue) {
		w.listened = append(w.listened, queue)
	}
	dbos.ListenQueues(w.ctx, w.listened...)
	return nil
}
