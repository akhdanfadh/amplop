package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
	// The test program runs as amplop in [TestWorkerTimeZone], in a zone
	// that must exist on any machine: this embeds the zone database.
	_ "time/tzdata"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
)

// worker names a missing or bad setting before opening a database.
func TestWorkerSettings(t *testing.T) {
	const (
		url  = "postgres://u:p@127.0.0.1:1/amplop"
		keys = "1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
		site = "https://mail.example.com"
		// Nothing listens on port 1, so a worker that went on would fail
		// there instead.
		search = "http://127.0.0.1:1"
		store  = "http://127.0.0.1:1"
	)
	cases := map[string]struct{ url, name, site, keys, search, store, want string }{
		"no database":     {"", "", site, keys, search, store, "AMPLOP_DATABASE_URL"},
		"bad worker name": {url, "w 1", site, keys, search, store, "AMPLOP_WORKER_NAME"},
		"no public URL":   {url, "", "", keys, search, store, "AMPLOP_PUBLIC_URL"},
		"no keys":         {url, "", site, "", search, store, "AMPLOP_ENCRYPTION_KEYS"},
		"no search URL":   {url, "", site, keys, "", store, "AMPLOP_MEILISEARCH_URL"},
		"no object store": {url, "", site, keys, search, "", "AMPLOP_S3_ENDPOINT"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AMPLOP_HTTP_ADDR", "")
			t.Setenv("AMPLOP_DATABASE_URL", c.url)
			t.Setenv("AMPLOP_WORKER_NAME", c.name)
			t.Setenv("AMPLOP_PUBLIC_URL", c.site)
			t.Setenv("AMPLOP_ENCRYPTION_KEYS", c.keys)
			t.Setenv("AMPLOP_MEILISEARCH_URL", c.search)
			t.Setenv("AMPLOP_MEILISEARCH_KEY", "a-test-master-key")
			t.Setenv("AMPLOP_S3_ENDPOINT", c.store)
			t.Setenv("AMPLOP_S3_ACCESS_KEY_ID", "test-key-id")
			t.Setenv("AMPLOP_S3_SECRET_ACCESS_KEY", "test-secret-access-key")

			err := run(context.Background(), []string{"worker"}, discard)

			require.ErrorContains(t, err, c.want)
		})
	}
}

// A search index that does not answer stops the worker.
func TestWorkerSearchDown(t *testing.T) {
	// A port of its own: the worker takes it before asking the index.
	t.Setenv("AMPLOP_HTTP_ADDR", "127.0.0.1:0")
	// A real database: the name's lock, taken first, needs one.
	t.Setenv("AMPLOP_DATABASE_URL", postgrestest.Empty(t))
	t.Setenv("AMPLOP_WORKER_NAME", "")
	t.Setenv("AMPLOP_PUBLIC_URL", "https://mail.example.com")
	t.Setenv("AMPLOP_ENCRYPTION_KEYS", "1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	t.Setenv("AMPLOP_MEILISEARCH_URL", "http://127.0.0.1:1")
	t.Setenv("AMPLOP_MEILISEARCH_KEY", "a-test-master-key")
	t.Setenv("AMPLOP_S3_ENDPOINT", "http://127.0.0.1:1")
	t.Setenv("AMPLOP_S3_ACCESS_KEY_ID", "test-key-id")
	t.Setenv("AMPLOP_S3_SECRET_ACCESS_KEY", "test-secret-access-key")

	err := run(context.Background(), []string{"worker"}, discard)

	require.ErrorContains(t, err, "list search indexes")
}

// The worker, as the program runs it, answers health checks on its address,
// runs a job serve saved, the reset link a request asked for, and leaves
// every schedule it saves active, so each fires on its own.
func TestWorker(t *testing.T) {
	// Given serve and the worker running on one migrated database, and a
	// password reset link asked for through serve, as the web app asks.
	url, outside := postgrestest.Migrated(t), searchAndStore(t)
	serveAddr, workerAddr := freeAddr(t), freeAddr(t)
	setServeEnv(t, serveAddr, url)
	t.Setenv("AMPLOP_MEILISEARCH_URL", outside)
	t.Setenv("AMPLOP_S3_ENDPOINT", outside)
	t.Setenv("AMPLOP_WORKER_NAME", "")
	startServe(t, serveAddr)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+serveAddr+"/api/v0/password-reset/links", strings.NewReader(`{"email":"alex@example.com"}`))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	response.Body.Close()
	require.Equal(t, http.StatusAccepted, response.StatusCode)

	// When the worker starts.
	t.Setenv("AMPLOP_HTTP_ADDR", workerAddr)
	startCommand(t, "worker", workerAddr)

	// Then it runs the link's job to its end, and no schedule is paused.
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	// A cleanup of the worker's may start a run of its own.
	var status string
	for deadline := microtime.Now().Add(10 * time.Second); status != "SUCCESS" && microtime.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
		err := conn.QueryRow(t.Context(), "SELECT status FROM dbos.workflow_status WHERE name = 'amplop.password-reset-link'").Scan(&status)
		require.NoError(t, err)
	}
	assert.Equal(t, "SUCCESS", status)
	client, err := dbos.NewClient(t.Context(), dbos.ClientConfig{DatabaseURL: url, AppName: dbosutil.AppName, Logger: discard})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, dbos.Shutdown(client, time.Second)) })
	schedules, err := dbos.ListSchedules(client)
	require.NoError(t, err)
	require.NotEmpty(t, schedules)
	for _, schedule := range schedules {
		assert.Equal(t, dbos.ScheduleStatusActive, schedule.Status, schedule.ScheduleName)
	}
}

// searchAndStore starts a stand-in for Meilisearch and the object store
// that answers what a worker asks at its start, and returns its address:
// a list holding one index that is not amplop's, and the creation of
// amplop's bucket. A worker that touched the other index would fail.
func searchAndStore(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/indexes":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"results":[{"uid":"another_app"}],"offset":0,"limit":100,"total":1}`)
		case r.Method == http.MethodPut && r.URL.Path == "/amplop":
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// The worker counts time in UTC whatever the machine's zone, as its log
// times show: DBOS names each scheduled run after its time in the
// process's zone, so workers in different zones would run one hour's
// cleanup twice.
func TestWorkerTimeZone(t *testing.T) {
	// Given amplop started as its own process in a zone 7 hours east of
	// UTC, as amplop worker, with a search index that does not answer.
	command := exec.CommandContext(t.Context(), os.Args[0], "worker")
	command.Env = []string{
		runMainEnv + "=1",
		"TZ=Asia/Jakarta",
		"AMPLOP_HTTP_ADDR=127.0.0.1:0",
		"AMPLOP_DATABASE_URL=postgres://u:p@127.0.0.1:1/amplop",
		"AMPLOP_PUBLIC_URL=https://mail.example.com",
		"AMPLOP_ENCRYPTION_KEYS=1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=",
		"AMPLOP_MEILISEARCH_URL=http://127.0.0.1:1",
		"AMPLOP_MEILISEARCH_KEY=a-test-master-key",
		"AMPLOP_S3_ENDPOINT=http://127.0.0.1:1",
		"AMPLOP_S3_ACCESS_KEY_ID=test-key-id",
		"AMPLOP_S3_SECRET_ACCESS_KEY=test-secret-access-key",
	}

	// When it stops there.
	output, err := command.CombinedOutput()

	// Then the line saying why carries a UTC time.
	require.Error(t, err, "worker did not fail: %s", output)
	assert.Regexp(t, `(?m)^time=\S+Z level=ERROR msg="amplop failed"`, string(output))
}

// The worker names its own connections "amplop worker" and its name in
// pg_stat_activity, so an operator tells them from serve's and from
// another worker's.
func TestWorkerApplicationName(t *testing.T) {
	// Given a worker running with a name.
	url, addr := postgrestest.Migrated(t), freeAddr(t)
	setWorkerEnv(t, addr, url, "w1")
	startCommand(t, "worker", addr)

	// When the database lists its sessions.
	names := applicationNames(t, url)

	// Then the worker's own connections carry the name.
	assert.Contains(t, names, "amplop worker w1")
}

// The worker fails on a busy address before it opens the database or
// logs a start.
func TestWorkerBusyPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { listener.Close() })
	setWorkerEnv(t, listener.Addr().String(), "postgres://u:p@127.0.0.1:1/amplop", "")
	var out bytes.Buffer

	err = run(t.Context(), []string{"worker"}, slog.New(slog.NewTextHandler(&out, nil)))

	require.ErrorIs(t, err, syscall.EADDRINUSE)
	assert.Empty(t, out.String())
}

// setWorkerEnv sets every setting the worker reads, for a worker named name,
// "" for the default, answering at addr on the database at url, with a
// stand-in for Meilisearch and the object store.
func setWorkerEnv(t *testing.T, addr, url, name string) {
	t.Helper()
	outside := searchAndStore(t)
	setServeEnv(t, addr, url)
	t.Setenv("AMPLOP_MEILISEARCH_URL", outside)
	t.Setenv("AMPLOP_S3_ENDPOINT", outside)
	t.Setenv("AMPLOP_WORKER_NAME", name)
}
