package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
)

var discard = slog.New(slog.DiscardHandler)

// runMainEnv names the variable that makes the test program run [main]
// instead of the tests, so a test can start amplop as its own process.
const runMainEnv = "AMPLOP_TEST_RUN_MAIN"

// TestMain runs [main] when [runMainEnv] is set, and otherwise starts
// PostgreSQL for the package's tests, though only some take a database.
func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) != "" {
		main()
		os.Exit(0)
	}
	postgrestest.Main(m, postgrestest.Options{Up: postgres.Migrate})
}

// startCommand runs the command, serve or worker, until the test ends, and
// fails the test if it stops before it answers health checks at addr, with
// its error, or does not stop cleanly once the test ends.
func startCommand(t *testing.T, command, addr string) {
	t.Helper()
	done := make(chan error, 1)
	// The test's context ends just before its cleanups run.
	go func() { done <- run(t.Context(), []string{command}, discard) }()
	stopped := false
	t.Cleanup(func() {
		if stopped {
			return
		}
		// serve gives in-flight requests 5 seconds to finish; the worker
		// gives DBOS up to 7 more.
		select {
		case err := <-done:
			assert.NoError(t, err, "%s did not stop cleanly", command)
		case <-time.After(15 * time.Second):
			t.Errorf("%s did not stop", command)
		}
	})

	// The worker answers once DBOS has launched, which takes longer than
	// serve's start. The port is taken before that, so a check connects
	// and then waits: each gives up after a second.
	client := &http.Client{Timeout: time.Second}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		select {
		case err := <-done:
			stopped = true
			require.FailNow(t, command+" stopped before it answered", "%v", err)
		default:
		}
		response, err := client.Get("http://" + addr + "/api/v0/health")
		if err == nil {
			response.Body.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	require.FailNow(t, command+" did not answer")
}

// freeAddr returns a loopback address with a port nothing listens on.
func freeAddr(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()

	return listener.Addr().String()
}

func TestRunUsage(t *testing.T) {
	cases := [][]string{nil, {"unknown"}, {"serve", "extra"}, {"migrate", "extra"}, {"health", "extra"}, {"worker", "extra"}, {"export"}, {"export", "a", "b"}, {"search"}, {"search", "other"}, {"search", "rebuild", "extra"}}
	for _, args := range cases {
		err := run(context.Background(), args, discard)
		require.ErrorIs(t, err, errUsage, "run(%q)", args)
	}
}

// applicationNames returns the application_name of every other session on
// the database at url.
func applicationNames(t *testing.T, url string) []string {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())

	rows, err := conn.Query(t.Context(), "SELECT application_name FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()")
	require.NoError(t, err)
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return names
}
