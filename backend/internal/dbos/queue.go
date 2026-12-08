package dbos

import (
	"slices"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// Queues group workflows that share a limit. Enqueuers name them, so they
// are fixed like the workflows' names.
const (
	// emailQueue runs every workflow that sends amplop's own email, so one
	// limit on it, e.g. sends at once, protects the SMTP account.
	emailQueue = "amplop.email"

	// googleQueue runs the workflows that call Google for background work,
	// e.g. revoking a disconnected account's token.
	googleQueue = "amplop.google"

	// googleSendQueue runs the workflows that send members' messages through
	// Gmail. A run keeps its place in a queue's limit until it ends, and
	// priority orders only waiting runs, so a member's send would wait
	// behind long runs on googleQueue were it there.
	googleSendQueue = "amplop.google-send"

	// contentQueue runs the workflows that delete message content from
	// the content store, which call no provider.
	contentQueue = "amplop.content"

	// searchQueue runs the workflows that write to the search index, one
	// at a time for each member and side by side for different members.
	searchQueue = "amplop.search"

	// searchRebuildQueue runs the rebuilds of every member's search index
	// that amplop search rebuild asks for. Each waits for the members'
	// rebuilds on searchQueue, so it cannot run in a member's partition.
	searchRebuildQueue = "amplop.search-rebuild"

	// noQueue is a name no queue has. A worker listens to it alone until
	// it listens to a queue of its own.
	//
	// NOTE: DBOS reads an empty listen set as every queue: "calling with no
	// names clears the filter, restoring the default of listening to every
	// queue" (dbos.ListenQueues).
	noQueue = "amplop.no-queue"
)

// Listen makes the worker take runs from queue too. The function that
// registers a workflow calls it right after, with the queue the
// workflow's runs use, so a worker takes runs only from the queues whose
// workflows it runs.
//
// NOTE: DBOS v1.8.0 claims a run before finding its workflow unregistered,
// and the run then waits for this executor, so a worker that registers
// the workflow could not take it. DBOS documents neither, and no test
// checks it on an upgrade.
func (w *Worker) Listen(queue string) {
	if !slices.Contains(w.listened, queue) {
		w.listened = append(w.listened, queue)
	}
	dbos.ListenQueues(w.ctx, w.listened...)
}

// registerSearchQueue registers [searchQueue], partitioned by member with
// one run at a time in each partition, polled as [Jobs.QueuePoll] says,
// and saves those settings over any saved before. It returns DBOS's error
// saving it.
//
// DESIGN: unlike the other queues' limits, one run at a time per member
// is what keeps the index correct, not a load setting: a search run reads
// the messages when it runs, so the last run writes the latest state only
// while no two of a member's runs overlap. Every start therefore restores
// it, and a runtime change lasts only until the next start.
func (w *Worker) registerSearchQueue() error {
	_, err := dbos.RegisterQueue(w.ctx, searchQueue,
		dbos.WithPartitionConcurrency(1),
		dbos.WithQueueBasePollingInterval(w.jobs.QueuePoll),
		dbos.WithQueueOnConflict(dbos.QueueConflictAlwaysUpdate),
	)
	return err
}

// registerQueue registers the queue name, polled as [Jobs.QueuePoll] says,
// keeping its saved settings if it exists. It returns DBOS's error saving
// it.
func (w *Worker) registerQueue(name string) error {
	// Its limits can be changed while DBOS runs, and DBOS's default would
	// reset them to the options here at every start. DBOS saves the poll
	// with the limits, so a queue saved before keeps its own.
	_, err := dbos.RegisterQueue(w.ctx, name,
		dbos.WithQueueBasePollingInterval(w.jobs.QueuePoll),
		dbos.WithQueueOnConflict(dbos.QueueConflictNeverUpdate),
	)
	return err
}
