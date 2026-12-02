package servertest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/hashicorp/go-gatedio"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/config"
	amplopdbos "amplop/internal/dbos"
	"amplop/internal/googleemulator"
	"amplop/internal/httpapi"
	"amplop/internal/logging"
	"amplop/internal/meilisearch"
	"amplop/internal/postgrestest"
	"amplop/internal/s3"
	"amplop/internal/server"
)

// The settings every server of a test program shares, so the "with users"
// template's saved secrets and links stay valid in every test.
const (
	// publicURL is where members would open amplop: links in emails start
	// with it, and Google sends a browser back to it. Tests reach the
	// server at [App.URL] instead.
	publicURL      = "https://mail.example.com"
	encryptionKeys = "1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
)

// deleteIndexesWait bounds the deletion of a test's search indexes, each
// of which takes Meilisearch milliseconds.
const deleteIndexesWait = 10 * time.Second

// stopWait bounds the wait for a server or worker to stop: serve gives
// requests 5 seconds, and the worker gives DBOS up to 7 more.
const stopWait = 20 * time.Second

// googleClient is the OAuth client the kit registers in a test's Google
// emulator and gives the server.
var googleClient = googleemulator.Client{ID: "amplop-test.apps.googleusercontent.com", Secret: "amplop-test-secret"}

// Options says how [Start] starts amplop. The zero value starts it from
// the "with users" template, without Gmail.
type Options struct {
	// Empty starts from a migrated database with no accounts, e.g. for a
	// test of the first administrator's setup, instead of the "with users"
	// template. [App.Admin] and [App.Member] then fail the test.
	Empty bool
	// Gmail, if set, starts a Google emulator with this seed, with the
	// kit's OAuth client added, and points the server's Google settings
	// at it; [App.Gmail] is the emulator.
	Gmail *googleemulator.Seed
	// Settings are environment variables, e.g. AMPLOP_SETUP_TOKEN, read as
	// amplop reads its own, over the kit's, e.g. the test's database URL.
	// AMPLOP_ENCRYPTION_KEYS and AMPLOP_PUBLIC_URL stay the kit's: the
	// template's secrets and links depend on them. The search index prefix
	// and the bucket, which no variable sets, are always the test's own.
	Settings map[string]string
	// RequestTimeout, if set, is each request's time, which the server's
	// settings carry to its API, e.g. for a test of a request that runs out
	// of it.
	RequestTimeout time.Duration
}

// App is amplop started for one test.
type App struct {
	// Client sends requests as the web app does (see [NewClient]),
	// signed in as no one.
	Client *http.Client
	// URL is where the server answers, e.g. http://127.0.0.1:41234.
	URL *url.URL
	// Clock is the clock the server and its workers count by, and date
	// what they save and send by. It starts at the program's start time,
	// cut to the second, and moves only when the test moves it.
	//
	// Rows made while it stands still share one time, and sessions and
	// outgoing messages list rows of one time in the order of their random
	// IDs: a test that checks an order moves the clock between the rows it
	// makes.
	//
	// Moving it leaves these times real:
	//   - The emulator's ID tokens expire an hour after it issues them, by
	//     real time, and amplop checks them by the clock: connect Gmail
	//     before moving the clock more than an hour.
	//   - A Retry-After date from Gmail is a real time: a moved clock
	//     shortens the wait it asks for, to none once past it.
	//   - DBOS fires schedules and ends durable sleeps by real time: a test
	//     fires a schedule itself, and a sleep holds [App.WaitForJobs] for
	//     its real length.
	//   - DBOS dates its runs by real time, and amplop reads them by it: a
	//     moved clock neither makes syncing look stopped nor ages runs
	//     toward deletion.
	//   - The object store dates content by real time: once the clock is a
	//     day ahead, a cleanup run deletes content no message part names,
	//     however recently it was written.
	//   - Log lines carry real times.
	Clock *clockwork.FakeClock
	// DB is a pool on the test's database, for checks of what was saved.
	DB *pgxpool.Pool
	// Gmail is the test's Google emulator, nil without [Options.Gmail].
	Gmail *googleemulator.Emulator
	// Config is the settings the server and its workers run with, e.g. the
	// test's search index prefix and bucket.
	Config config.Config

	t        testing.TB
	empty    bool
	logs     *gatedio.ByteBuffer
	logger   *slog.Logger
	accepted map[string]bool // failed job runs already reported or expected
	worker   *Worker         // the worker StartWorker started, if any

	jobsOnce   sync.Once
	jobsClient dbos.Client
	jobsErr    error
}

// Start starts amplop's server for the test on a database of its own,
// returns once it answers, and stops it when the test ends. It fails the
// test if the server cannot be set up, or does not stop cleanly once the
// test ends. The server logs to the test's output and [App.Logs].
func Start(t testing.TB, options Options) *App {
	t.Helper()
	for _, name := range []string{"AMPLOP_ENCRYPTION_KEYS", "AMPLOP_PUBLIC_URL"} {
		_, set := options.Settings[name]
		require.False(t, set, "servertest keeps %s the same in every test", name)
	}

	// 1. Take a database: a copy of a template. Its drop is the first
	// cleanup, so it runs last, once nothing below uses the database.
	var dbURL string
	if options.Empty {
		dbURL = postgrestest.Migrated(t)
	} else {
		users, err := withUsers()
		require.NoError(t, err, "make the \"with users\" template")
		dbURL = users.template.Copy(t)
	}

	// 2. Start Gmail and read the settings, which name the emulator, with a
	// search index prefix and a bucket of the test's own; the indexes are
	// deleted when the test ends, after the server below stops.
	a := &App{t: t, empty: options.Empty, Clock: clockwork.NewFakeClockAt(programTime()), accepted: map[string]bool{}}
	if options.Gmail != nil {
		seed := *options.Gmail
		client := googleClient
		client.RedirectURIs = []string{httpapi.GoogleCallbackURL(mustParse(publicURL))}
		seed.Clients = append([]googleemulator.Client{client}, seed.Clients...)
		a.Gmail = googleemulator.Start(t, seed)
	}
	cfg, cleanup, err := newConfig(t.Context(), dbURL, a.Gmail, options.Settings)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, cleanup()) })
	if options.RequestTimeout != 0 {
		cfg.RequestTimeout = options.RequestTimeout
	}
	a.Config = cfg
	a.DB, err = pgxpool.New(t.Context(), dbURL)
	require.NoError(t, err)
	t.Cleanup(a.DB.Close)

	// 3. Log to a buffer the test reads, and to the test's output, before
	// serve logs its first line.
	a.logs = gatedio.NewByteBuffer()
	a.logger = logging.New(io.MultiWriter(a.logs, t.Output()))

	// 4. Serve, stopping before the cleanups above run.
	addr, stop, err := startServe(cfg, a.Clock.Now, a.logger)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, stop(), "serve did not stop cleanly") })
	a.URL = &url.URL{Scheme: "http", Host: addr}
	a.Client = NewClient(t)
	return a
}

// Logs returns what the server and the test's workers have logged so far,
// in amplop's text format, one line per record.
func (a *App) Logs() string {
	return a.logs.String()
}

// newConfig returns the settings for a server on the database at dbURL, with
// Gmail at gmail if not nil, and settings over the kit's, as [config.Parse]
// reads them. The search index prefix and the bucket are new; the bucket is
// created. It returns a function that deletes the indexes under the prefix,
// or an error if the settings are refused or the bucket cannot be made.
func newConfig(ctx context.Context, dbURL string, gmail *googleemulator.Emulator, settings map[string]string) (config.Config, func() error, error) {
	if outside == nil {
		return config.Config{}, nil, errors.New("servertest: call servertest.Main from the package's TestMain")
	}
	systems, err := outside()
	if err != nil {
		return config.Config{}, nil, err
	}
	env := map[string]string{
		"AMPLOP_DATABASE_URL":         dbURL,
		"AMPLOP_PUBLIC_URL":           publicURL,
		"AMPLOP_ENCRYPTION_KEYS":      encryptionKeys,
		"AMPLOP_MEILISEARCH_URL":      systems.searchURL,
		"AMPLOP_MEILISEARCH_KEY":      systems.searchKey,
		"AMPLOP_S3_ENDPOINT":          systems.store.String(),
		"AMPLOP_S3_ACCESS_KEY_ID":     storeAccessKeyID,
		"AMPLOP_S3_SECRET_ACCESS_KEY": storeSecretAccessKey,
	}
	if gmail != nil {
		env["AMPLOP_GOOGLE_CLIENT_ID"] = googleClient.ID
		env["AMPLOP_GOOGLE_CLIENT_SECRET"] = googleClient.Secret
		env["AMPLOP_GOOGLE_BASE_URL"] = gmail.BaseURL.String()
	}
	maps.Copy(env, settings)
	cfg, err := config.Parse(func(name string) string { return env[name] })
	if err != nil {
		return config.Config{}, nil, err
	}

	// Meilisearch lists a worker's indexes by prefix, so no prefix may
	// start another: each is as long as every other and ends in "_".
	cfg.Search.IndexPrefix = "t" + newName() + "_"
	cfg.S3.Bucket = "test-" + newName()
	if _, err := s3.Open(ctx, s3.Settings{
		Endpoint:        cfg.S3.Endpoint,
		AccessKeyID:     cfg.S3.AccessKeyID,
		SecretAccessKey: cfg.S3.SecretAccessKey,
		Bucket:          cfg.S3.Bucket,
	}); err != nil {
		return config.Config{}, nil, fmt.Errorf("create the test's bucket: %w", err)
	}
	deleteIndexes := func() error {
		index := meilisearch.New(cfg.Search.URL, cfg.Search.Key, cfg.Search.IndexPrefix)
		// Each deletion waits for Meilisearch's task; a stuck one would
		// hold the test's end without a word.
		ctx, cancel := context.WithTimeout(context.Background(), deleteIndexesWait)
		defer cancel()
		owners, err := index.Owners(ctx)
		if err != nil {
			return fmt.Errorf("list the search indexes under its prefix: %w", err)
		}
		var errs []error
		for _, owner := range owners {
			if err := index.DeleteOwner(ctx, owner); err != nil {
				errs = append(errs, fmt.Errorf("delete the test's search index of member %d: %w", owner, err))
			}
		}
		return errors.Join(errs...)
	}
	return cfg, deleteIndexes, nil
}

// startServe runs [server.Serve] with cfg, now, and logger on a new loopback
// listener, waits until it answers its health check, and returns its
// address and the function [run] returns for it. It returns serve's error
// if serve stops first, or an error if it cannot listen or the wait times
// out.
//
// DESIGN: waiting for the answer keeps a test that ends at once from
// stopping serve while it opens the database, which serve would report as
// its error.
func startServe(cfg config.Config, now func() time.Time, logger *slog.Logger) (string, func() error, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	stop, done := run(func(ctx context.Context) error {
		return server.Serve(ctx, cfg, now, logger, listener)
	})
	addr := listener.Addr().String()
	if err := waitReady("http://"+addr+"/api/v0/health", "serve", done); err != nil {
		return "", nil, errors.Join(err, stop())
	}
	return addr, stop, nil
}

// run calls process in the background. It returns a function that cancels
// process's context and returns process's error once it returns, or an
// error if it runs past stopWait; later calls return the first call's
// result. done closes when process returns.
func run(process func(context.Context) error) (stop func() error, done <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	returned := make(chan struct{})
	go func() {
		result <- process(ctx)
		close(returned)
	}()
	return sync.OnceValue(func() error {
		cancel()
		select {
		case err := <-result:
			return err
		case <-time.After(stopWait):
			return fmt.Errorf("still running %s after it was asked to stop", stopWait)
		}
	}), returned
}

// mustParse returns raw parsed, a URL this package writes itself.
func mustParse(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil {
		panic(err)
	}
	return u
}

// jobs returns the DBOS client the kit reads the test's jobs through,
// opened on first use and closed when the test ends.
func (a *App) jobs() (dbos.Client, error) {
	a.jobsOnce.Do(func() {
		a.jobsClient, a.jobsErr = newJobsClient(a.Config.DatabaseURL)
		if a.jobsErr == nil {
			a.t.Cleanup(func() { dbosShutdown(a.jobsClient) })
		}
	})
	return a.jobsClient, a.jobsErr
}

// newJobsClient opens a DBOS client of amplop's work on the database at
// url, logging nothing.
func newJobsClient(url string) (dbos.Client, error) {
	return dbos.NewClient(context.Background(), dbos.ClientConfig{
		DatabaseURL: url,
		AppName:     amplopdbos.AppName,
		Logger:      slog.New(slog.DiscardHandler),
	})
}
