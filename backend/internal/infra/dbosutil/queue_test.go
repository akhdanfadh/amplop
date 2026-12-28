package dbosutil

import (
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

// testQueues are the queues of the tests' own.
var testQueues = []string{"amplop.test-a", "amplop.test-b"}

// queueWorker launches a worker on url with the queues of [testQueues]
// and no workflows of its own.
func queueWorker(t *testing.T, url string) *Worker {
	t.Helper()

	worker, err := NewWorker(t.Context(), databaseSettings(url), "amplop test", "worker", DefaultSettings(), discard)
	require.NoError(t, err)
	for _, name := range testQueues {
		require.NoError(t, worker.AddQueue(name, dbos.QueueConflictNeverUpdate))
	}
	require.NoError(t, worker.Launch())
	return worker
}

// Restarting the worker keeps each queue's saved settings, e.g. a
// concurrency limit set at runtime.
func TestQueueKept(t *testing.T) {
	for _, name := range testQueues {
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

// A new database's queues are polled as the worker's settings say, so a test
// can have a run taken as soon as it is queued.
func TestQueuePoll(t *testing.T) {
	// Given a worker polling every 10 milliseconds on a new database.
	settings := DefaultSettings()
	settings.QueuePoll = 10 * time.Millisecond
	worker, err := NewWorker(t.Context(), databaseSettings(postgrestest.Migrated(t)), "amplop test", "worker", settings, discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })
	for _, name := range testQueues {
		require.NoError(t, worker.AddQueue(name, dbos.QueueConflictNeverUpdate))
	}

	// When its queues are read back.
	polls := map[string]time.Duration{}
	for _, name := range testQueues {
		queue, err := dbos.RetrieveQueue(worker.ctx, name)
		require.NoError(t, err)
		polls[name] = queue.GetPollingInterval()
	}

	// Then each polls at that pace.
	for name, poll := range polls {
		assert.Equal(t, 10*time.Millisecond, poll, name)
	}
}
