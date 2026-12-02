package servertest

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	toxiproxy "github.com/Shopify/toxiproxy/v2"
	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	amplopdbos "amplop/internal/dbos"
	"amplop/internal/server"
)

// readyWait bounds the wait for serve or a worker to answer its health
// check, which a worker does once DBOS has launched.
const readyWait = 30 * time.Second

// testJobs returns the waits and retries of every worker in a test
// program: amplop's retry counts, with every wait shortened, so a job that
// retries or gives up ends within a test.
//
// DESIGN: every worker on a database, the "with users" template's
// included, takes the same values: DBOS saves a queue's poll interval with
// the queue at a worker's first start, and keeps it at later ones.
func testJobs() amplopdbos.Jobs {
	jobs := amplopdbos.DefaultJobs()
	jobs.CheckDelay = 100 * time.Millisecond
	jobs.GiveUpDelay = 100 * time.Millisecond
	for _, retries := range []*amplopdbos.Retries{
		&jobs.SendRetries, &jobs.CheckRetries, &jobs.LinkRetries, &jobs.NoticeRetries, &jobs.ListRetries,
		&jobs.RevokeRetries, &jobs.ContentRetries, &jobs.SearchRetries, &jobs.SyncRetries,
	} {
		retries.Base = 10 * time.Millisecond
		retries.Ceiling = 50 * time.Millisecond
	}
	jobs.QueuePoll = 20 * time.Millisecond
	return jobs
}

// relayServer returns the Toxiproxy server the program's relays belong to;
// its HTTP API never starts.
var relayServer = sync.OnceValue(func() *toxiproxy.ApiServer {
	return toxiproxy.NewServer(toxiproxy.NewMetricsContainer(prometheus.NewRegistry()), zerolog.Nop())
})

// Worker is a background worker started by [App.StartWorker].
type Worker struct {
	app *App
	id  string
	// relay carries the worker's connections to PostgreSQL. A stopped
	// worker's relay stays up until a restart or the test's end, so the
	// connections the worker left open still show in PostgreSQL.
	relay *toxiproxy.Proxy
	stop  func() error // nil while the worker is not running
}

// StartWorker starts a background worker for the test, with the ID
// "worker", on the test's database, settings, and clock, and stops it when
// the test ends. It returns once the worker answers its health check,
// which it does once DBOS has launched. It fails the test if the worker
// stops before, or does not stop cleanly once the test ends. An app has one
// worker: a second call fails the test.
//
// Before the worker starts, every schedule [amplopdbos.Schedules] lists is
// saved paused, so none fires on its own; a test fires one with
// [dbos.TriggerSchedule] through [App.Jobs]. The worker waits and retries
// as amplop does, with every wait shortened to milliseconds.
//
// DESIGN: the worker reaches PostgreSQL through a relay of its own, so
// [Worker.Crash] can cut it off as a crashed process is cut off.
func (a *App) StartWorker(t testing.TB) *Worker {
	t.Helper()
	// Two workers under one ID would each resume the other's runs.
	require.Nil(t, a.worker, "the app already has a worker; restart it instead")
	w := &Worker{app: a, id: "worker"}
	a.worker = w

	client, err := a.jobs()
	require.NoError(t, err)
	require.NoError(t, pauseSchedules(client))
	// The cleanup comes first, so a start that fails still ends its relay.
	t.Cleanup(func() {
		if w.stop != nil {
			assert.NoError(t, w.halt(), "worker %s did not stop cleanly", w.id)
		}
		if w.relay != nil {
			w.relay.Stop()
		}
	})
	require.NoError(t, w.start())
	return w
}

// Stop stops the worker as a signal stops it, and fails the test unless
// its run returns nil.
func (w *Worker) Stop(t testing.TB) {
	t.Helper()
	require.NotNil(t, w.stop, "worker %s is not running", w.id)
	require.NoError(t, w.halt(), "worker %s did not stop cleanly", w.id)
}

// Crash stops the worker as a crash does: its relay closes every
// connection to PostgreSQL and refuses new ones, then its context is
// cancelled, so the runs it was running stay unfinished, for
// [Worker.Restart] to resume. It fails the test unless the run returns
// nil, as [Worker.Stop] does.
//
// NOTE: the run returns nil, as after a stop: stopping DBOS and its client
// needs no database. A crash differs from a stop in what the worker can
// still save once it is cut off: on a stop, a step that runs on past the
// cancel, e.g. a Gmail send saving Gmail's answer, still writes; after a
// crash it can send nothing more, though a statement PostgreSQL received
// before the cut may still commit.
func (w *Worker) Crash(t testing.TB) {
	t.Helper()
	require.NotNil(t, w.stop, "worker %s is not running", w.id)
	w.relay.Stop()
	require.NoError(t, w.halt(), "worker %s did not stop cleanly after its crash", w.id)
}

// Restart starts a stopped or crashed worker again under its ID, through
// a fresh relay, so it resumes the runs it left unfinished. It fails the
// test as [App.StartWorker] does.
func (w *Worker) Restart(t testing.TB) {
	t.Helper()
	require.Nil(t, w.stop, "worker %s is still running", w.id)
	require.NoError(t, w.start())
}

// start starts the worker through a new relay, ending the old one, and
// waits until it answers its health check. It returns the run's error if
// the run ends first, or an error if it cannot start the relay or the wait
// times out.
func (w *Worker) start() error {
	a := w.app
	dbURL, err := url.Parse(a.Config.DatabaseURL)
	if err != nil {
		return err
	}
	if w.relay != nil {
		w.relay.Stop()
	}
	w.relay = toxiproxy.NewProxy(relayServer(), "worker-"+newName(), "127.0.0.1:0", dbURL.Host)
	if err := w.relay.Start(); err != nil {
		return fmt.Errorf("start the worker's relay to PostgreSQL: %w", err)
	}
	relayed := *dbURL
	relayed.Host = w.relay.Listen
	cfg := a.Config
	cfg.DatabaseURL = relayed.String()
	cfg.WorkerID = w.id

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	stop, done := run(func(ctx context.Context) error {
		return server.RunWorker(ctx, cfg, testJobs(), a.Clock.Now, a.logger, listener)
	})
	w.stop = stop
	if err := waitReady("http://"+listener.Addr().String()+"/", "worker "+w.id, done); err != nil {
		return errors.Join(err, w.halt())
	}
	return nil
}

// halt stops the worker's run and returns its error. The relay stays up.
func (w *Worker) halt() error {
	err := w.stop()
	w.stop = nil
	return err
}

// waitReady waits until a health check at target, of the process what
// names, is answered. It returns an error if done closes first, or if no
// answer comes within readyWait.
func waitReady(target, what string, done <-chan struct{}) error {
	ctx, cancel := context.WithTimeout(context.Background(), readyWait)
	defer cancel()
	// The process listens before it serves, so the request waits in the
	// listener's queue until it serves, or fails once it stops.
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	answered := make(chan error, 1)
	go func() {
		resp, err := http.DefaultClient.Do(request)
		if err == nil {
			resp.Body.Close() //nolint:errcheck // Only the answer's arrival counts; a failed close loses nothing.
		}
		answered <- err
	}()
	select {
	case err := <-answered:
		return err
	case <-done:
		return fmt.Errorf("%s stopped before it answered", what)
	}
}

// pauseSchedules saves every schedule a worker may save, paused, through
// client: a worker's start keeps a saved schedule's status.
func pauseSchedules(client dbos.Client) error {
	if err := dbos.ApplySchedules(client, amplopdbos.Schedules()); err != nil {
		return err
	}
	for _, spec := range amplopdbos.Schedules() {
		if err := dbos.PauseSchedule(client, spec.ScheduleName); err != nil {
			return err
		}
	}
	return nil
}

// Jobs returns a DBOS client of the test's jobs, e.g. to fire a schedule
// with [dbos.TriggerSchedule] or to list runs. It is closed when the test
// ends.
func (a *App) Jobs(t testing.TB) dbos.Client {
	t.Helper()
	client, err := a.jobs()
	require.NoError(t, err)
	return client
}
