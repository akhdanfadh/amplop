package dbos

import (
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

// queueWorker launches a worker on url with no workflows of its own.
func queueWorker(t *testing.T, url string) *Worker {
	t.Helper()

	worker, err := NewWorker(url, "worker", Services{}, DefaultJobs(), discard)
	require.NoError(t, err)
	require.NoError(t, worker.Launch())
	return worker
}

// Restarting the worker keeps each queue's saved settings, e.g. a
// concurrency limit set at runtime.
func TestQueueKept(t *testing.T) {
	for _, name := range []string{emailQueue, googleQueue, googleSendQueue} {
		t.Run(name, func(t *testing.T) {
			// Given a worker whose queue got a limit while it ran.
			url := postgrestest.Migrated(t)
			first := queueWorker(t, url)
			queue, err := dbos.RetrieveQueue(first.ctx, name)
			require.NoError(t, err)
			require.NoError(t, queue.SetGlobalConcurrency(first.ctx, new(1)))
			require.NoError(t, first.Shutdown())

			// When the worker starts again.
			second := queueWorker(t, url)
			t.Cleanup(func() { assert.NoError(t, second.Shutdown()) })

			// Then the limit is still there.
			queue, err = dbos.RetrieveQueue(second.ctx, name)
			require.NoError(t, err)
			assert.Equal(t, new(1), queue.GetGlobalConcurrency())
		})
	}
}

// A new database's queues are polled as the worker's jobs say, so a test
// can have a run taken as soon as it is queued.
func TestQueuePoll(t *testing.T) {
	// Given a worker polling every 10 milliseconds on a new database.
	jobs := DefaultJobs()
	jobs.QueuePoll = 10 * time.Millisecond
	worker, err := NewWorker(postgrestest.Migrated(t), "worker", Services{}, jobs, discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })

	// When its queues are read back.
	polls := map[string]time.Duration{}
	for _, name := range []string{emailQueue, googleQueue, googleSendQueue, contentQueue, searchQueue, searchRebuildQueue} {
		queue, err := dbos.RetrieveQueue(worker.ctx, name)
		require.NoError(t, err)
		polls[name] = queue.GetPollingInterval()
	}

	// Then each polls at that pace.
	for name, poll := range polls {
		assert.Equal(t, 10*time.Millisecond, poll, name)
	}
}

// A worker takes runs only from the queues whose workflows it runs: without
// Google settings, sends stay queued for a worker that has them.
func TestListenedQueues(t *testing.T) {
	url := postgrestest.Migrated(t)
	listened := func(services Services) []string {
		worker, err := NewWorker(url, "worker", services, DefaultJobs(), discard)
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })
		return dbos.ListenedQueues(worker.ctx)
	}

	assert.Equal(t, []string{noQueue}, listened(Services{}))
	assert.Equal(t, []string{emailQueue}, listened(Services{PasswordResetLinks: &fakeLinks{}}))
	assert.Equal(t, []string{googleQueue, googleSendQueue},
		listened(Services{AccountRemovals: &fakeRemovals{}, OutgoingMessages: newFakeSends()}))
	assert.Equal(t, []string{contentQueue}, listened(Services{MessageContent: &fakeContent{}}))
	assert.Equal(t, []string{googleQueue}, listened(Services{MessageBodies: &fakeBodies{}}))
	assert.Equal(t, []string{searchQueue}, listened(Services{SearchIndex: &fakeSearch{}}))
	assert.Equal(t, []string{searchRebuildQueue}, listened(Services{SearchRebuild: &fakeRebuild{}}))
	assert.Equal(t, []string{searchQueue, searchRebuildQueue},
		listened(Services{SearchIndex: &fakeSearch{}, SearchRebuild: &fakeRebuild{}}))
}
