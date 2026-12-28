package server

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/config"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/httpapi"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
)

// A request in flight when the copy becomes ready ends with the answer it
// began with, and the next one on the same connection gets the ready copy's.
func TestServingSwitch(t *testing.T) {
	// Given a copy that is not ready, holding a request on a connection its
	// client keeps.
	entered, release := make(chan struct{}), make(chan struct{})
	notReady := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/held" {
			close(entered)
			<-release
		}
		w.WriteHeader(http.StatusTeapot)
	})
	listener := newListener(t)
	base := "http://" + listener.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	s, _ := startServing(ctx, listener, notReady, discard)
	done := make(chan struct{})
	t.Cleanup(func() {
		cancel()
		receive(t, done, "the copy did not stop")
	})
	var dials atomic.Int64
	kept := &http.Client{Transport: &http.Transport{
		MaxConnsPerHost: 1,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dials.Add(1)
			return (&net.Dialer{}).DialContext(ctx, network, address)
		},
	}}
	t.Cleanup(kept.CloseIdleConnections)
	held := make(chan answer, 1)
	go func() { held <- send(kept, http.MethodGet, base+"/held") }()
	receive(t, entered, "the request did not reach the handler")

	// When the copy becomes ready, which a client on another connection sees,
	// and the held request is let go.
	go func() {
		defer close(done)
		s.untilStopped(httpapi.New(discard, nil, httpapi.Options{}), 0)
	}()
	other := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(other.CloseIdleConnections)
	switched := assert.Eventually(t, func() bool {
		return send(other, http.MethodGet, base+"/api/v0/ready").status == http.StatusOK
	}, shutdownTimeout, time.Millisecond, "the copy did not become ready")
	close(release)
	before := receive(t, held, "the held request got no answer")
	after := send(kept, http.MethodGet, base+"/api/v0/ready")

	// Then
	require.True(t, switched)
	require.NoError(t, before.err)
	assert.Equal(t, http.StatusTeapot, before.status)
	require.NoError(t, after.err)
	assert.Equal(t, http.StatusOK, after.status)
	assert.Equal(t, int64(1), dials.Load(), "the connection was not kept")
}

// With a stop delay, a write sent as the stop begins is answered on the
// connection the client kept, and the ready check says the copy is stopping.
// After the delay the copy is gone.
func TestServingStopDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given a ready copy with a stop delay, and a client's kept connection.
		const delay = 15 * time.Second
		copied := startReady(t, delay)
		require.Equal(t, http.StatusOK, copied.send(http.MethodGet, "/api/v0/ready").status)

		// When a stop is asked for, and the client writes once the copy has
		// done all it does at once.
		copied.askStop()
		synctest.Wait()
		write := copied.send(http.MethodPost, "/api/v0/write")
		ready := copied.send(http.MethodGet, "/api/v0/ready")

		// Then
		require.NoError(t, write.err, "the write got no answer")
		assert.Equal(t, http.StatusNoContent, write.status, write.body)
		require.NoError(t, ready.err)
		assert.Equal(t, http.StatusServiceUnavailable, ready.status)
		assert.Equal(t, "1", ready.header.Get(httpapi.RetryAfterHeader))
		assert.Contains(t, ready.body, httpapi.ProblemPrefix+"stopping")
		assert.Equal(t, int64(1), copied.dials.Load(), "the connection was not kept")

		// The copy serves until the delay's last moment, and not after it.
		time.Sleep(delay - time.Nanosecond)
		synctest.Wait()
		assert.False(t, copied.stopped(), "the copy stopped before the delay passed")
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		assert.True(t, copied.stopped(), "the copy still serves after the delay")
		require.Error(t, copied.send(http.MethodGet, "/api/v0/ready").err)
		// A proxy's checks through the delay are no failure in the log.
		assert.Contains(t, copied.logs.String(), "status=503")
		assert.NotContains(t, copied.logs.String(), "level=WARN")
	})
}

// A copy stops only once the requests in flight have ended, so what they
// use, e.g. the database's connections, can close after it.
func TestServingDrains(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given a ready copy whose handler holds a write.
		copied := startReady(t, 0)
		copied.hold = make(chan struct{})
		held := make(chan answer, 1)
		go func() { held <- copied.send(http.MethodPost, "/api/v0/write") }()
		synctest.Wait()

		// When a stop is asked for, and then the write is let go.
		copied.askStop()
		synctest.Wait()
		stoppedBefore := copied.stopped()
		close(copied.hold)
		write := <-held
		<-copied.done

		// Then
		assert.False(t, stoppedBefore, "the copy stopped with a request in flight")
		require.NoError(t, write.err, "the write got no answer")
		assert.Equal(t, http.StatusNoContent, write.status, write.body)
	})
}

// A copy that loses its name's lock during the stop delay stops at once,
// since another copy may run its jobs, and the loss is what ended it.
func TestServingNameLostInDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given a copy in its stop delay.
		copied := startReady(t, time.Hour)
		copied.askStop()
		synctest.Wait()
		require.False(t, copied.stopped())
		began := microtime.Now()

		// When it loses its name.
		copied.serving.end(ErrNameLost)
		<-copied.done

		// Then
		assert.Zero(t, time.Since(began), "the copy waited on")
		assert.ErrorIs(t, context.Cause(copied.work), ErrNameLost)
	})
}

// lateStop is a context whose end is still on its way: once asked closes it
// has ended, but what [context.AfterFunc] ties to it never runs. AfterFunc
// uses the method of that name where a context has one, and a Done of its own.
type lateStop struct {
	context.Context
	asked chan struct{}
}

func (s lateStop) Done() <-chan struct{} { return s.asked }

func (s lateStop) Err() error {
	select {
	case <-s.asked:
		return context.Canceled
	default:
		return nil
	}
}

func (lateStop) AfterFunc(func()) (stop func() bool) {
	return func() bool { return false }
}

// A copy asked to stop before it is ready never becomes ready, and its work
// ends as cut short, also when the stop has not reached the work yet.
func TestServingStoppedEarly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given a copy that has just been asked to stop.
		stop := lateStop{t.Context(), make(chan struct{})}
		var logs strings.Builder
		s, work := startServing(stop, newPipeListener(), http.NotFoundHandler(), slog.New(slog.NewTextHandler(&logs, nil)))
		notReady := s.handler.Load()
		close(stop.asked)

		// When its start comes to its end.
		s.untilStopped(httpapi.New(discard, nil, httpapi.Options{}), 0)

		// Then
		assert.Same(t, notReady, s.handler.Load(), "the copy answered as a ready one")
		assert.NotContains(t, logs.String(), "amplop is ready")
		assert.ErrorIs(t, context.Cause(work), errStoppedEarly)
	})
}

// A copy whose work ended while it started, here as it lost its name's lock,
// never becomes ready, and the loss stays what ended it.
func TestServingEndedEarly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given
		var logs strings.Builder
		s, work := startServing(t.Context(), newPipeListener(), http.NotFoundHandler(), slog.New(slog.NewTextHandler(&logs, nil)))
		notReady := s.handler.Load()
		s.end(ErrNameLost)

		// When its start comes to its end all the same.
		s.untilStopped(httpapi.New(discard, nil, httpapi.Options{}), 0)

		// Then
		assert.Same(t, notReady, s.handler.Load(), "the copy answered as a ready one")
		assert.NotContains(t, logs.String(), "amplop is ready")
		assert.ErrorIs(t, context.Cause(work), ErrNameLost)
	})
}

// A copy that serves a web app loads it, and warns if its build has none. A
// build that cannot be read fails the start.
func TestLoadWebApp(t *testing.T) {
	built := fstest.MapFS{"_shell.html": {Data: []byte("<!DOCTYPE html>")}}
	const warning = `level=WARN msg="this build has no web app; paths outside /api answer 404"`
	for name, c := range map[string]struct {
		files  fs.FS
		role   config.Role
		loaded bool
		err    string // a part of the error's text; empty for none
		log    string // a part of the log; empty for no line
	}{
		"a build is loaded":                    {files: built, role: config.RoleAPI, loaded: true},
		"no build is a warning":                {files: fstest.MapFS{}, role: config.RoleAll, log: warning},
		"files that cannot be read fail":       {files: os.DirFS(filepath.Join(t.TempDir(), "missing")), role: config.RoleAll, err: "load web app: "},
		"a worker loads none":                  {files: built, role: config.RoleWorker},
		"a worker without a build is no worry": {files: fstest.MapFS{}, role: config.RoleWorker},
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			var logs strings.Builder

			// When
			build, err := loadWebApp(t.Context(), c.files, c.role, slog.New(slog.NewTextHandler(&logs, nil)))

			// Then
			if c.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, c.err)
			}
			assert.Equal(t, c.loaded, build != nil)
			if c.log == "" {
				assert.Empty(t, logs.String())
			} else {
				assert.Contains(t, logs.String(), c.log)
			}
		})
	}
}

// holdUpdate returns the settings of a copy in the role api on a new database
// whose update waits until the test ends, and the function that waits until
// the copy has come that far: the test holds the table of applied migrations.
func holdUpdate(t *testing.T) (cfg config.Config, wait func()) {
	t.Helper()
	dbURL := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), dbURL)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	_, err = conn.Exec(t.Context(), "BEGIN; LOCK TABLE goose_db_version IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	return config.Config{Role: config.RoleAPI, Database: databaseSettings(dbURL)}, func() {
		t.Helper()
		postgrestest.WaitForLockBy(t, conn, "amplop migrate", "the start did not wait for the table")
	}
}

// A copy that updates the database serves its web app meanwhile, so a browser
// can load it and wait there.
func TestRunWebAppDuringUpdate(t *testing.T) {
	// Given a copy with a web app, whose update waits.
	cfg, wait := holdUpdate(t)
	files := fstest.MapFS{"_shell.html": {Data: []byte("<!DOCTYPE html>")}}
	listener := newListener(t)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, DefaultJobs(), microtime.Now, discard, listener, files) }()
	t.Cleanup(func() {
		stop()
		assert.NoError(t, receive(t, done, "the start went on"))
	})
	wait()
	client := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(client.CloseIdleConnections)

	// When
	page := send(client, http.MethodGet, "http://"+listener.Addr().String()+"/security")

	// Then
	require.NoError(t, page.err)
	assert.Equal(t, http.StatusOK, page.status)
	assert.Equal(t, "<!DOCTYPE html>", page.body)
}

// A copy whose server fails while it starts ends the start, and [Run]
// returns the server's error once, beside the start's own.
func TestRunServerFails(t *testing.T) {
	// Given a copy whose update waits.
	cfg, wait := holdUpdate(t)
	listener := &failingListener{Listener: newListener(t), fail: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- Run(t.Context(), cfg, DefaultJobs(), microtime.Now, discard, listener) }()
	wait()

	// When its server can take no more connections.
	close(listener.fail)

	// Then the start ends, though the table is still held.
	err := receive(t, done, "the start went on without a server")
	require.ErrorIs(t, err, errAccept)
	require.ErrorContains(t, err, context.Canceled.Error())
	assert.Equal(t, 1, strings.Count(err.Error(), errAccept.Error()), err)
}

// A start that a stop cut short is no failure, whatever it returned, but one
// that may have left DBOS's work running is. The line about it carries the
// start's error, and none if there was none.
func TestStartCutShort(t *testing.T) {
	unfinished := errors.Join(context.Canceled, dbosutil.ErrShutdownUnfinished)
	for name, c := range map[string]struct {
		cause, err error
		want       bool
		attrs      []slog.Attr
	}{
		"a stop before ready, with the start's error, is no failure": {errStoppedEarly, context.Canceled, true, []slog.Attr{slog.Any("err", context.Canceled)}},
		"a stop before ready, with no error, is no failure":          {errStoppedEarly, nil, true, nil},
		"a stop before ready that left work running is a failure":    {errStoppedEarly, unfinished, false, nil},
		"a stop after ready was not cut short":                       {context.Canceled, nil, false, nil},
		"a start that failed by itself was not cut short":            {context.Canceled, errAccept, false, nil},
		"a lost name was not cut short":                              {ErrNameLost, context.Canceled, false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			// When
			got, attrs := startCutShort(c.cause, c.err)

			// Then
			assert.Equal(t, c.want, got)
			assert.Equal(t, c.attrs, attrs)
		})
	}
}

// readyCopy is a ready copy on in-memory connections, with a client that
// keeps one connection to it. It answers POST /api/v0/write with 204.
type readyCopy struct {
	// hold, if a test sets it before it sends a write, keeps the write in its
	// handler until it closes.
	hold    chan struct{}
	serving *serving
	work    context.Context // of the copy's work
	askStop context.CancelFunc
	client  *http.Client
	dials   atomic.Int64     // how often client connected
	logs    *strings.Builder // read it only once the copy has stopped
	done    chan struct{}    // closes once the copy has stopped
}

// startReady returns a ready copy with the stop delay given. A test calls it
// inside [synctest.Test]; the copy is stopped when the test ends.
func startReady(t *testing.T, delay time.Duration) *readyCopy {
	t.Helper()
	listener := newPipeListener()
	ctx, cancel := context.WithCancel(context.Background())
	logs := &strings.Builder{}
	logger := slog.New(slog.NewTextHandler(logs, nil))
	s, work := startServing(ctx, listener, http.NotFoundHandler(), logger)
	c := &readyCopy{serving: s, work: work, askStop: cancel, logs: logs, done: make(chan struct{})}
	c.client = &http.Client{Transport: &http.Transport{
		MaxConnsPerHost: 1,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			c.dials.Add(1)
			return listener.dial(ctx, network, address)
		},
	}}
	api := httpapi.New(logger, nil, httpapi.Options{})
	huma.Register(api.Public(), huma.Operation{
		OperationID: "write", Method: http.MethodPost, Path: "/write", Summary: "Write", Tags: []string{"Health"},
	}, func(context.Context, *struct{}) (*struct{}, error) {
		if c.hold != nil {
			<-c.hold
		}
		return nil, nil
	})
	go func() {
		defer close(c.done)
		c.serving.untilStopped(api, delay)
	}()
	// Also after a failure: synctest panics, ending every test, if a
	// goroutine of the test outlives it.
	t.Cleanup(func() {
		cancel()
		<-c.done
		c.client.CloseIdleConnections()
	})
	synctest.Wait()
	return c
}

// send sends a request to the copy as its own web app does.
func (c *readyCopy) send(method, path string) answer {
	return send(c.client, method, "http://amplop.test"+path)
}

// stopped reports whether the copy has stopped.
func (c *readyCopy) stopped() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// answer is what a client got for one request: err, or the rest.
type answer struct {
	status int
	header http.Header
	body   string
	err    error
}

// send sends a request without a body, as amplop's own web app does, and
// returns the answer read to its end.
func send(client *http.Client, method, url string) answer {
	request, err := http.NewRequest(method, url, nil)
	if err != nil {
		return answer{err: err}
	}
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	resp, err := client.Do(request)
	if err != nil {
		return answer{err: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return answer{status: resp.StatusCode, header: resp.Header, body: string(body), err: err}
}

// errAccept is the failure of a [failingListener].
var errAccept = errors.New("no more connections")

// failingListener stands in for a system's listener that breaks: it takes no
// connection, and fails once fail closes.
type failingListener struct {
	net.Listener
	fail chan struct{}
}

func (l *failingListener) Accept() (net.Conn, error) {
	<-l.fail
	return nil, errAccept
}

// pipeListener is a listener on in-memory connections, which synctest's
// clock can pass.
type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn), closed: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr {
	return &net.TCPAddr{}
}

// dial opens a connection to the listener, as [http.Transport] asks for one.
func (l *pipeListener) dial(context.Context, string, string) (net.Conn, error) {
	ours, theirs := net.Pipe()
	select {
	case l.conns <- theirs:
		return ours, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
