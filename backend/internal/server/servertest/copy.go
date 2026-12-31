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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	toxiproxy "github.com/Shopify/toxiproxy/v2"
	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/hashicorp/go-gatedio"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/config"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/logging"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server"
)

// loopback is the address every copy listens on.
const loopback = "127.0.0.1"

// readyWait bounds the wait for a copy to say it is ready. It only reports a
// hang.
const readyWait = 30 * time.Second

// readyPoll is the wait between two looks at whether a copy is ready.
const readyPoll = 10 * time.Millisecond

// stopWait bounds the wait for a copy to stop. It outlasts the time a copy
// gives requests to finish, for a copy that runs jobs the time it gives DBOS
// to shut down, and the time its locks take to be let go.
const stopWait = 20 * time.Second

// locksFreePoll is the wait between two looks at whether a stopped copy's
// locks are free.
const locksFreePoll = 5 * time.Millisecond

// errByItself reports a run that returned before it was asked to stop.
var errByItself = errors.New("stopped by itself")

// Role says which part of amplop a copy runs, as [server.Run] takes it.
// The kit's zero value is [API], while amplop start runs all when
// AMPLOP_ROLE is unset.
type Role int

const (
	// API answers the API, as the role api does.
	API Role = iota
	// Worker runs background work, as the role worker does.
	Worker
	// All does both, as the role all does.
	All
)

// configRole returns amplop's role for r.
func (r Role) configRole() config.Role {
	switch r {
	case Worker:
		return config.RoleWorker
	case All:
		return config.RoleAll
	}
	return config.RoleAPI
}

// CopyOptions says how [Deployment.LaunchCopy] starts a copy. The zero
// value starts an API copy with the kit's settings.
type CopyOptions struct {
	// Role is the part of amplop the copy runs.
	Role Role
	// Settings are environment variables, e.g. AMPLOP_SETUP_TOKEN or
	// AMPLOP_WORKER_NAME, read as amplop reads its own, over the kit's, e.g.
	// the program's Meilisearch. AMPLOP_DATABASE_URL,
	// AMPLOP_DATABASE_PASSWORD, and AMPLOP_PUBLIC_URL stay the kit's: every
	// copy runs on the deployment's database, and the template's links depend
	// on the public URL. AMPLOP_ROLE is [CopyOptions.Role]. The search index
	// prefix, which no variable sets, is always the deployment's.
	Settings map[string]string
	// RequestTimeout, if set, is each request's time, which the copy's
	// settings carry to its API, e.g. for a test of a request that runs out
	// of it.
	RequestTimeout time.Duration
	// HashMemory, if set, is the KiB the copy's password hashes may use,
	// which its settings carry to identity. With less than one hash needs,
	// a request that checks a saved hash answers 500 at once, and one that
	// makes a new hash waits until its time is up.
	HashMemory int64
}

// Copy is one run of amplop in a role in a deployment. A run that ended
// stays ended: a test starts a new copy with the same options instead, as
// Go's exec.Cmd cannot be started twice.
type Copy struct {
	// URL is where the copy answers, e.g. http://127.0.0.1:41234: its API,
	// or a worker's two health checks.
	URL *url.URL
	// Config is the settings the copy runs with, e.g. its role and its
	// worker name. Its Database names the copy's relay to the
	// deployment's database.
	Config config.Config

	deployment *Deployment
	number     int    // its place in the order the deployment's copies were launched
	workerName string // the name of a copy that runs jobs, empty for an API copy
	logs       *gatedio.ByteBuffer
	run        *process

	// observed, which the deployment's mu guards, says the test has seen
	// the run end, or was told it did.
	observed bool
}

// StartCopy launches a copy as [Deployment.LaunchCopy] does and returns
// once it is ready, as [Copy.WaitReady] waits.
func (d *Deployment) StartCopy(t testing.TB, options CopyOptions) *Copy {
	t.Helper()
	c := d.LaunchCopy(t, options)
	c.WaitReady(t)
	return c
}

// LaunchCopy starts a copy of amplop for the test on the deployment's
// database, clock, and Gmail, with options, and returns at once: the copy
// listens before its run starts, so [Copy.URL] is known, and a request
// sent before the copy is ready is answered as [server.Run] answers it then,
// e.g. 503 updating for an operation. The copy logs to the test's output, to
// [Copy.Logs], and to [Deployment.Logs]. When the test ends, a
// copy still running is stopped as [Copy.Stop] stops it, and one that
// stopped by itself fails the test, unless the test waited for that with
// [Copy.WaitExit]. These failures go to t: a copy launched with a t that
// records failures for a test to check reports them there, after the
// check.
//
// It fails the test if the settings set one the kit keeps or AMPLOP_ROLE,
// or if amplop refuses them.
//
// A copy that runs jobs pauses every schedule it saves before it starts,
// so none fires on its own; a test fires one by name with
// [dbos.TriggerSchedule] through [Deployment.Jobs]. It waits and retries
// as amplop does, with every wait shortened to milliseconds.
//
// DESIGN: every copy reaches PostgreSQL through a relay of its own, so
// [Copy.Crash] can cut it off as a crashed process is cut off.
func (d *Deployment) LaunchCopy(t testing.TB, options CopyOptions) *Copy {
	t.Helper()
	require.Contains(t, []Role{API, Worker, All}, options.Role, "servertest has no such role")
	_, set := options.Settings["AMPLOP_ROLE"]
	require.False(t, set, "servertest sets AMPLOP_ROLE from CopyOptions.Role")
	for _, name := range fixedSettings {
		_, set := options.Settings[name]
		require.False(t, set, "servertest keeps %s the same in every copy", name)
	}
	cfg, err := copyConfig(d.dbURL, d.Gmail, d.indexPrefix, d.contentFolder, options.Settings)
	require.NoError(t, err, "the copy's settings")
	if options.RequestTimeout != 0 {
		cfg.RequestTimeout = options.RequestTimeout
	}
	cfg.HashMemory = options.HashMemory

	// 1. Listen and open the relay, so the copy has its address before a
	// test reads it.
	run, err := newProcess(options.Role, cfg)
	require.NoError(t, err)
	c := &Copy{deployment: d, URL: run.url, Config: run.cfg, logs: gatedio.NewByteBuffer(), run: run}

	if options.Role != API {
		c.workerName = cfg.WorkerName
	}
	d.mu.Lock()
	d.copies = append(d.copies, c)
	c.number = len(d.copies)
	d.mu.Unlock()

	// 2. Run, stopping before the deployment's cleanups run.
	output := &testOutput{w: t.Output()}
	t.Cleanup(func() {
		defer output.close()
		defer run.relay.Stop()
		if !c.seen() {
			assert.NoError(t, c.stop(false))
		}
	})
	logger := logging.New(io.MultiWriter(c.logs, d.logs, output))
	run.start(d.Clock.Now, logger)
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

// WaitReady waits until the copy says it is ready. It fails the test, with
// the run's error, if the run ends first, or if the copy is not ready within
// readyWait.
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
// run returns nil, or if it had stopped already. It returns once PostgreSQL
// has freed the copy's locks: the copy lock, and for a copy that runs jobs the
// one on its name.
func (c *Copy) Stop(t testing.TB) {
	t.Helper()
	require.NoError(t, c.stop(false))
}

// Crash cuts the copy's database connections, as a crash does, then stops
// it: its relay closes every connection to PostgreSQL and refuses new
// ones, then its context is cancelled, so the work it was doing stays
// unfinished, e.g. a job's run for a new worker under its name to resume.
// Calls to other systems already in flight, e.g. a send to Gmail, go on
// until the cancel reaches them. It fails the test as [Copy.Stop] does.
//
// NOTE: the run returns nil, as after a stop: stopping the HTTP server,
// DBOS, and its client needs no database. A crash differs from a stop in
// what the copy can still save once it is cut off: on a stop, a step that
// runs on past the cancel, e.g. a Gmail send saving Gmail's answer, still
// writes, as does a request still being served; after a crash it can send
// nothing more, though a statement PostgreSQL received before the cut may
// still commit. A copy that notices the cut at a lock's connection before
// the cancel reaches it returns the loss, wrapping [server.ErrLockLost],
// instead of nil; that alone passes too.
func (c *Copy) Crash(t testing.TB) {
	t.Helper()
	require.NoError(t, c.stop(true))
}

// SilenceDatabase makes PostgreSQL go silent for the copy, as a network that
// drops everything does: its relay keeps the copy's connections open, takes
// new ones, and carries nothing on any of them. The copy can still be stopped.
func (c *Copy) SilenceDatabase(t testing.TB) {
	t.Helper()
	for _, stream := range []string{"upstream", "downstream"} {
		// With a timeout of 0 it drops what it is given and closes nothing
		// (https://github.com/Shopify/toxiproxy#timeout).
		_, err := c.run.relay.Toxics.AddToxicJson(strings.NewReader(`{"type":"timeout","stream":"` + stream + `","attributes":{"timeout":0}}`))
		require.NoError(t, err)
	}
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
	// The cut may reach a copy's lock before the cancel does, and
	// that loss alone is a clean crash. errors.Unwrap sees only a single
	// wrapped loss, so a joined error or a run that stopped by itself
	// still fails.
	if crash && errors.Is(errors.Unwrap(err), server.ErrLockLost) {
		err = nil
	}
	switch {
	case errors.Is(err, errByItself):
		return fmt.Errorf("%s %w", c.describe(), err)
	case err != nil:
		return fmt.Errorf("%s did not stop cleanly: %w", c.describe(), err)
	}

	// PostgreSQL frees a lock when the lock's session ends, which may
	// come a moment after the run returned, e.g. after a cut or a ping
	// the stop cancelled: until then a new copy under the name would be
	// refused, and so would a command that asks for every copy to be
	// stopped. An operator would start either again.
	return c.waitLocksFree()
}

// waitLocksFree waits until no session holds the lock on the copy's worker
// name, if it has one, or the copy's own hold on the copy lock. It returns
// an error naming the copy if one still does after stopWait.
func (c *Copy) waitLocksFree() error {
	ctx, cancel := context.WithTimeout(context.Background(), stopWait)
	defer cancel()
	ticker := time.NewTicker(locksFreePoll)
	defer ticker.Stop()

	for {
		held, err := c.locksHeld(ctx)
		if err != nil {
			return fmt.Errorf("%s: look up its locks: %w", c.describe(), err)
		}
		if !held {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s still holds a lock %s after it stopped", c.describe(), stopWait)
		case <-ticker.C:
		}
	}
}

// locksHeld returns whether a session still holds one of the copy's locks.
// server hashes the name lock's key from "amplop.worker-name:" and the name.
func (c *Copy) locksHeld(ctx context.Context) (bool, error) {
	if c.workerName != "" {
		names, err := c.deployment.lockHolders(ctx, "amplop.worker-name:"+c.workerName)
		if len(names) > 0 || err != nil {
			return len(names) > 0, err
		}
	}

	// Copies may show under one name, e.g. two in the role api, so the copy
	// lock's sessions of that name are counted against the copies that still run.
	name := strings.TrimSpace(fmt.Sprintf("amplop %s %s", c.Config.Role, c.workerName))
	running := c.runningBeside()
	names, err := c.deployment.lockHolders(ctx, copyLock)
	holds := 0
	for _, holder := range names {
		if holder == name {
			holds++
		}
	}
	return holds > running, err
}

// copyLock is the text postgres hashes the copy lock's key from.
const copyLock = "amplop.copy"

// lockHolders returns the application_name of each session of the deployment's
// database that holds amplop's advisory lock on text.
func (d *Deployment) lockHolders(ctx context.Context, text string) ([]string, error) {
	// pg_locks shows an advisory lock's bigint key with its high half in
	// classid and its low half in objid (PostgreSQL manual, "pg_locks").
	const query = `
SELECT application_name FROM pg_locks JOIN pg_stat_activity USING (pid)
WHERE locktype = 'advisory' AND objsubid = 1 AND datname = current_database()
  AND (classid::bigint << 32 | objid::bigint) = hashtextextended($1, 0)`
	rows, err := d.DB.Query(ctx, query, text)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// runningBeside returns how many other copies of the deployment run in the
// copy's role and under its worker name.
func (c *Copy) runningBeside() int {
	d := c.deployment
	d.mu.Lock()
	defer d.mu.Unlock()
	running := 0
	for _, other := range d.copies {
		if other == c || other.Config.Role != c.Config.Role || other.workerName != c.workerName {
			continue
		}
		select {
		case <-other.run.done:
		default:
			running++
		}
	}
	return running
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

// describe names the copy in failures by its role and, for a copy that
// runs jobs, its name, e.g. copy 2 (all "worker", http://127.0.0.1:41234)
// or copy 1 (api, http://127.0.0.1:41233).
func (c *Copy) describe() string {
	if c.workerName != "" {
		return fmt.Sprintf("copy %d (%s %q, %s)", c.number, c.Config.Role, c.workerName, c.URL)
	}
	return fmt.Sprintf("copy %d (%s, %s)", c.number, c.Config.Role, c.URL)
}

// process is one run of amplop in a role: what a [Copy] runs, and what
// makes the "with users" template.
type process struct {
	cfg      config.Config // with the role and the relay's database URL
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
// listener, not when it returns. Run closes its listener on every
// return, a stop's cancel comes before that close, and the close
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
// listener for a run in role with cfg, which [process.start] starts. It
// returns an error if either cannot open.
func newProcess(role Role, cfg config.Config) (*process, error) {
	dbURL, err := url.Parse(cfg.Database.URL)
	if err != nil {
		return nil, err
	}
	relay := toxiproxy.NewProxy(relayServer(), "copy-"+newName(), loopback+":0", dbURL.Host)
	if err := relay.Start(); err != nil {
		return nil, fmt.Errorf("start the relay to PostgreSQL: %w", err)
	}
	relayed := *dbURL
	relayed.Host = relay.Listen
	cfg.Database.URL = relayed.String()
	cfg.Role = role.configRole()
	listener, err := net.Listen("tcp", loopback+":0")
	if err != nil {
		relay.Stop()
		return nil, err
	}
	p := &process{
		cfg:   cfg,
		url:   &url.URL{Scheme: "http", Host: listener.Addr().String()},
		relay: relay,
		done:  make(chan struct{}),
	}
	p.listener = &watchedListener{Listener: listener, closed: func() { p.byItself.Store(!p.stopAsked.Load()) }}
	return p, nil
}

// start runs the process in the background with now and logger.
func (p *process) start(now func() time.Time, logger *slog.Logger) {
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	go func() {
		p.err = server.Run(ctx, p.cfg, testJobs(), now, logger, p.listener)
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

// waitReady waits until the run answers the ready check with 200, asking
// every readyPoll. It returns an error with the run's if the run returns
// first, or one if the run is not ready within readyWait.
func (p *process) waitReady() error {
	ctx, cancel := context.WithTimeout(context.Background(), readyWait)
	defer cancel()
	ticker := time.NewTicker(readyPoll)
	defer ticker.Stop()

	for {
		ready, err := p.ready(ctx)
		if ready {
			return nil
		}
		select {
		case <-p.done:
			return appendCause(errors.New("stopped before it was ready"), p.err)
		case <-ctx.Done():
			return appendCause(fmt.Errorf("not ready within %s", readyWait), err)
		case <-ticker.C:
		}
	}
}

// ready reports whether the run answers the ready check with 200. It returns
// an error if the run does not answer.
func (p *process) ready(ctx context.Context) (bool, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url.JoinPath("/api/v0/ready").String(), nil)
	if err != nil {
		return false, err
	}
	// No connection of the kit's stays open for the run's stop to close.
	request.Close = true
	resp, err := http.DefaultClient.Do(request)
	if err != nil {
		return false, err
	}
	resp.Body.Close() //nolint:errcheck // Only the status counts; a failed close loses nothing.
	return resp.StatusCode == http.StatusOK, nil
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
// retries or gives up ends within a test. Each worker pauses the schedules
// it saves.
//
// DESIGN: every worker on a database, the "with users" template's
// included, takes the same values: DBOS saves a queue's poll interval with
// the queue at a worker's first start, and keeps it at later ones.
func testJobs() server.Jobs {
	jobs := server.DefaultJobs()
	jobs.Mail.CheckDelay = 100 * time.Millisecond
	jobs.Mail.GiveUpDelay = 100 * time.Millisecond
	jobs.Identity.DiscardDelay = 100 * time.Millisecond
	jobs.Identity.GiveUpDelay = 100 * time.Millisecond
	for _, retries := range []*dbosutil.Retries{
		&jobs.Identity.LinkRetries, &jobs.Identity.NoticeRetries, &jobs.Identity.StorageRetries,
		&jobs.Mail.SendRetries, &jobs.Mail.CheckRetries,
		&jobs.Mail.RevokeRetries, &jobs.Mail.ContentRetries, &jobs.Mail.SearchRetries, &jobs.Mail.SyncRetries,
	} {
		retries.Base = 10 * time.Millisecond
		retries.Ceiling = 50 * time.Millisecond
	}
	jobs.LaunchWait = 10 * time.Millisecond
	jobs.Kit.QueuePoll = 20 * time.Millisecond
	jobs.Kit.PauseSchedules = true
	return jobs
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
