package servertest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	toxiproxy "github.com/Shopify/toxiproxy/v2"
	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/hashicorp/go-gatedio"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	amplopdbos "amplop/internal/dbos"
	"amplop/internal/infra/config"
	"amplop/internal/infra/logging"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server"
	"amplop/internal/util/sensitive"
)

// loopback is the address every copy listens on.
const loopback = "127.0.0.1"

// readyWait bounds the wait for a copy to answer its health check, which a
// worker does once DBOS has launched.
const readyWait = 30 * time.Second

// stopWait bounds the wait for a copy to stop. It outlasts the time serve
// gives requests to finish, and, for a worker, that time and the time the
// worker gives DBOS to shut down together.
const stopWait = 20 * time.Second

// errByItself reports a run that returned before it was asked to stop.
var errByItself = errors.New("stopped by itself")

// Role says which of amplop's processes a copy runs. The zero value is
// [API].
type Role int

const (
	// API runs [server.Serve]: the API, as amplop serve does.
	API Role = iota
	// Worker runs [server.RunWorker]: background work, as amplop worker
	// does.
	Worker
)

// CopyOptions says how [Deployment.LaunchCopy] starts a copy. The zero
// value starts an API copy with the kit's settings.
type CopyOptions struct {
	// Role is the process the copy runs.
	Role Role
	// Settings are environment variables, e.g. AMPLOP_SETUP_TOKEN or
	// AMPLOP_WORKER_ID, read as amplop reads its own, over the kit's, e.g.
	// the program's Meilisearch. AMPLOP_DATABASE_URL, AMPLOP_PUBLIC_URL,
	// and AMPLOP_ENCRYPTION_KEYS stay the kit's: every copy runs on the
	// deployment's database, and the template's secrets and links depend on
	// the keys and the public URL. The search index prefix and the bucket,
	// which no variable sets, are always the deployment's.
	Settings map[string]string
	// RequestTimeout, if set, is each request's time, which the copy's
	// settings carry to its API, e.g. for a test of a request that runs out
	// of it.
	RequestTimeout time.Duration
}

// Copy is one run of amplop's server or worker in a deployment. A run
// that ended stays ended: a test starts a new copy with the same options
// instead, as Go's exec.Cmd cannot be started twice.
type Copy struct {
	// URL is where the copy answers, e.g. http://127.0.0.1:41234: an API
	// copy's API, or a worker's health check.
	URL *url.URL
	// Config is the settings the copy runs with, e.g. its worker ID. Its
	// DatabaseURL is the copy's relay to the deployment's database.
	Config config.Config

	deployment *Deployment
	number     int    // its place in the order the deployment's copies were launched
	workerID   string // a worker's ID, empty for an API copy
	logs       *gatedio.ByteBuffer
	run        *process

	// observed, which the deployment's mu guards, says the test has seen
	// the run end, or was told it did.
	observed bool
}

// StartCopy launches a copy as [Deployment.LaunchCopy] does and returns
// once it answers, as [Copy.WaitReady] waits.
func (d *Deployment) StartCopy(t testing.TB, options CopyOptions) *Copy {
	t.Helper()
	c := d.LaunchCopy(t, options)
	c.WaitReady(t)
	return c
}

// LaunchCopy starts a copy of amplop for the test on the deployment's
// database, clock, and Gmail, with options, and returns at once: the copy
// listens before its run starts, so [Copy.URL] is known, and a request
// sent before the copy serves waits for it. The copy logs to the test's
// output, to [Copy.Logs], and to [Deployment.Logs]. When the test ends, a
// copy still running is stopped as [Copy.Stop] stops it, and one that
// stopped by itself fails the test, unless the test waited for that with
// [Copy.WaitExit]. These failures go to t: a copy launched with a t that
// records failures for a test to check reports them there, after the
// check.
//
// It fails the test if the settings set one the kit keeps, if amplop
// refuses them, or if a worker's ID (AMPLOP_WORKER_ID) is held. An ID is
// held from a worker's launch until its run returns, and stays held
// after a run that returned [amplopdbos.ErrShutdownUnfinished]: the work
// DBOS left running goes on in the test's process.
//
// Before a worker starts, every schedule [amplopdbos.Schedules] lists is
// saved paused, so none fires on its own; a test fires one with
// [dbos.TriggerSchedule] through [Deployment.Jobs]. A worker waits and
// retries as amplop does, with every wait shortened to milliseconds.
//
// DESIGN: every copy reaches PostgreSQL through a relay of its own, so
// [Copy.Crash] can cut it off as a crashed process is cut off. Two
// workers under one ID would each resume the other's runs, and amplop
// does not refuse the second, so the kit does.
func (d *Deployment) LaunchCopy(t testing.TB, options CopyOptions) *Copy {
	t.Helper()
	require.Contains(t, []Role{API, Worker}, options.Role, "servertest has no such role")
	for _, name := range fixedSettings {
		_, set := options.Settings[name]
		require.False(t, set, "servertest keeps %s the same in every copy", name)
	}
	cfg, err := copyConfig(d.dbURL, d.Gmail, d.indexPrefix, d.bucket, options.Settings)
	require.NoError(t, err, "the copy's settings")
	if options.RequestTimeout != 0 {
		cfg.RequestTimeout = options.RequestTimeout
	}
	if options.Role == Worker {
		client, err := d.jobs()
		require.NoError(t, err)
		require.NoError(t, pauseSchedules(client))
	}

	// 1. Listen and open the relay, so the copy has its address before a
	// test reads it.
	run, err := newProcess(options.Role, cfg)
	require.NoError(t, err)
	c := &Copy{deployment: d, URL: run.url, Config: run.cfg, logs: gatedio.NewByteBuffer(), run: run}

	// 2. Number the copy and take a worker's ID in one step, so two
	// launches at once cannot both take it.
	d.mu.Lock()
	d.copies++
	c.number = d.copies
	if options.Role == Worker {
		c.workerID = cfg.WorkerID
		err = d.holdWorkerID(c)
	}
	d.mu.Unlock()
	if err != nil {
		run.close()
		require.FailNow(t, err.Error())
	}

	// 3. Run, stopping before the deployment's cleanups run.
	output := &testOutput{w: t.Output()}
	t.Cleanup(func() {
		defer output.close()
		defer run.relay.Stop()
		if !c.seen() {
			assert.NoError(t, c.stop(false))
		}
	})
	logger := logging.New(io.MultiWriter(c.logs, d.logs, output))
	run.start(d.Clock.Now, logger, c.exited)
	return c
}

// testOutput writes to a test's output until it is closed, then drops what
// it is given: work a run left running, e.g. a step DBOS did not wait
// for, may log after the test has ended, and Go's testing package panics
// on a write to the output of a test that has completed. No test forces
// such a late line.
type testOutput struct {
	mu     sync.Mutex
	w      io.Writer
	closed bool
}

func (o *testOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return len(p), nil
	}
	return o.w.Write(p)
}

// close makes later writes drop what they are given.
func (o *testOutput) close() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.closed = true
}

// holdWorkerID takes c's worker ID for c, or returns an error naming the
// copy that holds it. The caller holds d.mu.
func (d *Deployment) holdWorkerID(c *Copy) error {
	holder, held := d.workerIDs[c.workerID]
	if !held {
		d.workerIDs[c.workerID] = c
		return nil
	}
	select {
	case <-holder.run.done:
		return fmt.Errorf("worker ID %q is held: %s left work running when it stopped: %v", c.workerID, holder.describe(), holder.run.err)
	default:
		return fmt.Errorf("worker ID %q is held by %s", c.workerID, holder.describe())
	}
}

// exited frees c's worker ID once its run returned err, unless the run
// left DBOS work running.
func (c *Copy) exited(err error) {
	if c.workerID == "" || errors.Is(err, amplopdbos.ErrShutdownUnfinished) {
		return
	}
	d := c.deployment
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.workerIDs[c.workerID] == c {
		delete(d.workerIDs, c.workerID)
	}
}

// WaitReady waits until the copy answers its health check. It fails the
// test, with the run's error, if the run ends first, or if no answer comes
// within readyWait.
func (c *Copy) WaitReady(t testing.TB) {
	t.Helper()
	err := c.run.waitReady()
	if err == nil {
		return
	}
	select {
	case <-c.run.done:
		c.observe()
	default:
	}
	require.FailNow(t, c.describe()+" "+err.Error())
}

// WaitExit waits until the copy's run ends by itself, e.g. on an error at
// its start, and returns the run's error. It fails the test if the run
// goes on past postgrestest's time limit, which only reports a hang.
func (c *Copy) WaitExit(t testing.TB) error {
	t.Helper()
	postgrestest.Receive(t, c.run.done, "%s did not stop by itself", c.describe())
	c.observe()
	return c.run.err
}

// Stop stops the copy as a signal stops it, and fails the test unless its
// run returns nil, or if it had stopped already.
func (c *Copy) Stop(t testing.TB) {
	t.Helper()
	require.NoError(t, c.stop(false))
}

// Crash cuts the copy's database connections, as a crash does, then stops
// it: its relay closes every connection to PostgreSQL and refuses new
// ones, then its context is cancelled, so the work it was doing stays
// unfinished, e.g. a job's run for a new worker under its ID to resume.
// Calls to other systems already in flight, e.g. a send to Gmail, go on
// until the cancel reaches them. It fails the test as [Copy.Stop] does.
//
// NOTE: the run returns nil, as after a stop: stopping serve, DBOS, and
// their clients needs no database. A crash differs from a stop in what the
// copy can still save once it is cut off: on a stop, a step that runs on
// past the cancel, e.g. a Gmail send saving Gmail's answer, still writes,
// as does a request still being served; after a crash it can send nothing
// more, though a statement PostgreSQL received before the cut may still
// commit.
func (c *Copy) Crash(t testing.TB) {
	t.Helper()
	require.NoError(t, c.stop(true))
}

// Logs returns what the copy has logged so far, in amplop's text format,
// one line per record.
func (c *Copy) Logs() string {
	return c.logs.String()
}

// stop ends the copy's run, after cutting its relay if crash, and returns
// an error unless the run returns nil once asked to stop: also if it had
// stopped by itself, or the test saw it end before.
func (c *Copy) stop(crash bool) error {
	if c.observe() {
		return fmt.Errorf("%s has stopped already", c.describe())
	}
	// Asked first, so a run that ends on its lost connections did not
	// stop by itself.
	c.run.stopAsked.Store(true)
	if crash {
		c.run.relay.Stop()
	}
	err := c.run.stop()
	switch {
	case errors.Is(err, errByItself):
		return fmt.Errorf("%s %w", c.describe(), err)
	case err != nil:
		return fmt.Errorf("%s did not stop cleanly: %w", c.describe(), err)
	}
	return nil
}

// observe records that the test has seen, or was told, that the run ended,
// and returns whether it had been before.
func (c *Copy) observe() bool {
	d := c.deployment
	d.mu.Lock()
	defer d.mu.Unlock()
	before := c.observed
	c.observed = true
	return before
}

// seen returns whether the test has seen, or was told, that the run
// ended.
func (c *Copy) seen() bool {
	d := c.deployment
	d.mu.Lock()
	defer d.mu.Unlock()
	return c.observed
}

// describe names the copy in failures, e.g. copy 2 (worker "worker",
// http://127.0.0.1:41234).
func (c *Copy) describe() string {
	if c.workerID != "" {
		return fmt.Sprintf("copy %d (worker %q, %s)", c.number, c.workerID, c.URL)
	}
	return fmt.Sprintf("copy %d (API, %s)", c.number, c.URL)
}

// process is one run of serve or a worker: what a [Copy] runs, and what
// makes the "with users" template.
type process struct {
	role     Role
	cfg      config.Config // with the relay's database URL
	listener net.Listener
	url      *url.URL
	// relay carries the run's connections to PostgreSQL. It stays up after
	// a stop until the copy's test ends, so the connections a stopped run
	// left open still show in PostgreSQL.
	relay  *toxiproxy.Proxy
	cancel context.CancelFunc
	done   chan struct{} // closes once the run has returned
	err    error         // the run's error, set before done closes
	// stopAsked is set before the kit cuts the relay or cancels the run's
	// context.
	stopAsked atomic.Bool
	// byItself says the run closed its listener before the kit asked it to
	// stop.
	byItself atomic.Bool
}

// watchedListener calls closed on its first Close, then closes the
// listener it wraps.
//
// DESIGN: a run decides whether it stopped by itself when it closes its
// listener, not when it returns. Serve and RunWorker close their listener
// on every return, a stop's cancel comes before that close, and the close
// is what a test or a wait for the run's answer sees first: a test that
// saw a run end by itself and then stops it must not find the stop asked
// for before the run returned.
type watchedListener struct {
	net.Listener
	once   sync.Once
	closed func()
}

func (l *watchedListener) Close() error {
	l.once.Do(l.closed)
	return l.Listener.Close()
}

// relayServer returns the Toxiproxy server the program's relays belong to;
// its HTTP API never starts.
var relayServer = sync.OnceValue(func() *toxiproxy.ApiServer {
	return toxiproxy.NewServer(toxiproxy.NewMetricsContainer(prometheus.NewRegistry()), zerolog.Nop())
})

// newProcess opens a relay to the database cfg names and a loopback
// listener for a run of role with cfg, which [process.start] starts. It
// returns an error if either cannot open.
func newProcess(role Role, cfg config.Config) (*process, error) {
	dbURL, err := url.Parse(cfg.DatabaseURL.Reveal())
	if err != nil {
		return nil, err
	}
	relay := toxiproxy.NewProxy(relayServer(), "copy-"+newName(), loopback+":0", dbURL.Host)
	if err := relay.Start(); err != nil {
		return nil, fmt.Errorf("start the relay to PostgreSQL: %w", err)
	}
	relayed := *dbURL
	relayed.Host = relay.Listen
	cfg.DatabaseURL = sensitive.NewText(relayed.String())
	listener, err := net.Listen("tcp", loopback+":0")
	if err != nil {
		relay.Stop()
		return nil, err
	}
	p := &process{
		role:  role,
		cfg:   cfg,
		url:   &url.URL{Scheme: "http", Host: listener.Addr().String()},
		relay: relay,
		done:  make(chan struct{}),
	}
	p.listener = &watchedListener{Listener: listener, closed: func() { p.byItself.Store(!p.stopAsked.Load()) }}
	return p, nil
}

// close frees the listener and the relay of a process that never started.
func (p *process) close() {
	p.listener.Close() //nolint:errcheck // Nothing used it; a failed close loses nothing.
	p.relay.Stop()
}

// start runs the process in the background with now and logger, and calls
// exited, if not nil, with the run's error once it returns, before done
// closes.
func (p *process) start(now func() time.Time, logger *slog.Logger, exited func(error)) {
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	go func() {
		var err error
		switch p.role {
		case API:
			err = server.Serve(ctx, p.cfg, now, logger, p.listener)
		case Worker:
			err = server.RunWorker(ctx, p.cfg, testJobs(), now, logger, p.listener)
		}
		p.err = err
		if exited != nil {
			exited(err)
		}
		close(p.done)
	}()
}

// stop cancels the run's context and returns the run's error once it
// returns, wrapped in errByItself if it had closed its listener before
// the stop was asked for. It returns an error if the run goes on past stopWait. The
// caller calls it once: a second call would wait again.
func (p *process) stop() error {
	p.stopAsked.Store(true)
	p.cancel()
	select {
	case <-p.done:
	case <-time.After(stopWait):
		return fmt.Errorf("still running %s after it was asked to stop", stopWait)
	}
	if p.byItself.Load() {
		return appendCause(errByItself, p.err)
	}
	return p.err
}

// waitReady waits until the run answers a health check. It returns an
// error with the run's if the run returns first, or one if no answer comes
// within readyWait.
func (p *process) waitReady() error {
	path := "/api/v0/health"
	if p.role == Worker {
		// The worker answers every path.
		path = "/"
	}
	ctx, cancel := context.WithTimeout(context.Background(), readyWait)
	defer cancel()
	// The run listens before it serves, so the request waits in the
	// listener's queue until it serves, or fails once it stops.
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url.JoinPath(path).String(), nil)
	if err != nil {
		return err
	}
	// No connection of the kit's stays open for the run's stop to close.
	request.Close = true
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
		if err == nil {
			return nil
		}
		// A run that returns closes its listener first, which fails the
		// request.
		select {
		case <-p.done:
		case <-ctx.Done():
			return fmt.Errorf("answered no health check within %s: %w", readyWait, err)
		}
	case <-p.done:
	}
	return appendCause(errors.New("stopped before it answered"), p.err)
}

// appendCause returns err, followed by cause if cause is not nil.
func appendCause(err, cause error) error {
	if cause == nil {
		return err
	}
	return fmt.Errorf("%w: %w", err, cause)
}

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
func (d *Deployment) Jobs(t testing.TB) dbos.Client {
	t.Helper()
	client, err := d.jobs()
	require.NoError(t, err)
	return client
}
