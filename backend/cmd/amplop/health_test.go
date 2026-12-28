package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
)

// healthServer starts a server on IPv4 loopback answering the health path
// with status, and returns its port. Other paths answer 404.
func healthServer(t *testing.T, status int) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v0/health" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	require.NoError(t, err)
	return port
}

// noSecrets clears every setting amplop start needs but check-health does
// not.
func noSecrets(t *testing.T) {
	t.Helper()
	t.Setenv("AMPLOP_DATABASE_URL", "")
	t.Setenv("AMPLOP_ENCRYPTION_KEYS", "")
	t.Setenv("AMPLOP_SETUP_TOKEN", "")
}

// A server answering 200 on the configured address is healthy. An
// all-interfaces address reaches the server on IPv4 loopback, also [::].
func TestHealth(t *testing.T) {
	hosts := map[string]string{
		"loopback":            "127.0.0.1",
		"all IPv4 interfaces": "0.0.0.0",
		"all IPv6 interfaces": "::",
		"empty host":          "",
	}
	for name, host := range hosts {
		t.Run(name, func(t *testing.T) {
			noSecrets(t)
			t.Setenv("AMPLOP_HTTP_ADDR", net.JoinHostPort(host, healthServer(t, http.StatusOK)))

			err := run(context.Background(), []string{"check-health"}, discard)

			require.NoError(t, err)
		})
	}
}

// A server that answers anything but 200 is unhealthy, a redirect too.
func TestHealthStatus(t *testing.T) {
	for _, status := range []int{http.StatusMovedPermanently, http.StatusNotFound, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			noSecrets(t)
			t.Setenv("AMPLOP_HTTP_ADDR", net.JoinHostPort("127.0.0.1", healthServer(t, status)))

			err := run(context.Background(), []string{"check-health"}, discard)

			require.Error(t, err)
		})
	}
}

// Nothing listening is unhealthy.
func TestHealthDown(t *testing.T) {
	noSecrets(t)
	t.Setenv("AMPLOP_HTTP_ADDR", freeAddr(t))

	err := run(context.Background(), []string{"check-health"}, discard)

	require.Error(t, err)
}

// A server that never answers is unhealthy once the check's own time is
// up, with no deadline from the caller.
func TestHealthHung(t *testing.T) {
	// Given a server that holds every request until the test ends.
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	noSecrets(t)
	t.Setenv("AMPLOP_HTTP_ADDR", server.Listener.Addr().String())

	// When the check runs with a short limit.
	start := microtime.Now()
	err := checkCopy(context.Background(), healthPath, 100*time.Millisecond)

	// Then it fails at that limit instead of waiting.
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), 2*time.Second)
}

// The image's check uses a limit below the HEALTHCHECK's 5-second timeout.
func TestHealthTimeout(t *testing.T) {
	require.Equal(t, 3*time.Second, healthTimeout)
}

// An invalid address names its setting.
func TestHealthBadAddr(t *testing.T) {
	noSecrets(t)
	t.Setenv("AMPLOP_HTTP_ADDR", "localhost")

	err := run(context.Background(), []string{"check-health"}, discard)

	require.ErrorContains(t, err, "AMPLOP_HTTP_ADDR")
}

// A copy that serves passes both checks. One that still updates its database
// passes amplop check-health and fails amplop check-ready, which the image's
// health check runs, so nothing takes it for one that serves.
func TestStartChecks(t *testing.T) {
	// Given a copy whose update waits for the table of applied migrations,
	// which the test holds.
	addr, url := freeAddr(t), postgrestest.MigratedTo(t, olderVersion)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	_, err = conn.Exec(t.Context(), "BEGIN; LOCK TABLE goose_db_version IN SHARE MODE")
	require.NoError(t, err)
	setStartEnv(t, addr, url, "")
	waitReady := launchStart(t, addr, discard)
	postgrestest.WaitForLockBy(t, conn, "amplop migrate", "the copy's update did not wait")

	// When each check runs, and again once the update is done.
	check := func(name string) error { return run(t.Context(), []string{name}, discard) }
	aliveBefore, readyBefore := check("check-health"), check("check-ready")
	_, err = conn.Exec(t.Context(), "ROLLBACK")
	require.NoError(t, err)
	waitReady()
	aliveAfter, readyAfter := check("check-health"), check("check-ready")

	// Then
	require.NoError(t, aliveBefore)
	require.ErrorContains(t, readyBefore, "/api/v0/ready answered HTTP 503")
	require.NoError(t, aliveAfter)
	require.NoError(t, readyAfter)
}
