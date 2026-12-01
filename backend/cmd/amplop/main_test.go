package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/httpapi"
	"amplop/internal/postgrestest"
	"amplop/internal/repository/postgres"
)

var discard = slog.New(slog.DiscardHandler)

// TestMain starts PostgreSQL for the package's tests, though only
// [TestServe] takes a database.
func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Migrations{Up: postgres.Migrate})
}

// serve, as the program runs it, answers on a migrated database, and an
// operation that saves a job is accepted with its job saved: a server
// built without its job client would answer such operations 500.
func TestServe(t *testing.T) {
	// Given serve running with its settings in the environment, on a
	// migrated database.
	addr, url := freeAddr(t), postgrestest.Migrated(t)
	setServeEnv(t, addr, url)
	startServe(t, addr)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })

	// When a password reset link is asked for, as the web app asks.
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/api/v0/password-reset/links", strings.NewReader(`{"email":"alex@example.com"}`))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	require.NoError(t, err)

	// Then the request is accepted and its job is saved.
	assert.Equal(t, http.StatusAccepted, response.StatusCode, string(body))
	var jobs int64
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM dbos.workflow_status").Scan(&jobs))
	assert.Equal(t, int64(1), jobs)
}

// startServe runs serve until the test ends, and fails the test if serve
// stops before it answers at addr, with serve's error, or does not stop
// cleanly once the test ends.
func startServe(t *testing.T, addr string) {
	t.Helper()
	done := make(chan error, 1)
	// The test's context ends just before its cleanups run.
	go func() { done <- run(t.Context(), []string{"serve"}, discard) }()
	stopped := false
	t.Cleanup(func() {
		if stopped {
			return
		}
		// serve gives in-flight requests 5 seconds to finish.
		select {
		case err := <-done:
			assert.NoError(t, err, "serve did not stop cleanly")
		case <-time.After(10 * time.Second):
			t.Error("serve did not stop")
		}
	})

	for range 50 {
		select {
		case err := <-done:
			stopped = true
			require.FailNow(t, "serve stopped before it answered", "%v", err)
		default:
		}
		response, err := http.Get("http://" + addr + "/api/v0/health")
		if err == nil {
			response.Body.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	require.FailNow(t, "serve did not answer")
}

// setServeEnv sets every setting serve reads, for a server at addr on the
// database at url. Meilisearch and the object store are on port 1, where
// nothing answers: serve asks neither until a member searches or opens
// message content.
func setServeEnv(t *testing.T, addr, url string) {
	t.Helper()
	for name, value := range map[string]string{
		"AMPLOP_HTTP_ADDR":            addr,
		"AMPLOP_DATABASE_URL":         url,
		"AMPLOP_PUBLIC_URL":           "https://mail.example.com",
		"AMPLOP_ENCRYPTION_KEYS":      "1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=",
		"AMPLOP_MEILISEARCH_URL":      "http://127.0.0.1:1",
		"AMPLOP_MEILISEARCH_KEY":      "a-test-master-key",
		"AMPLOP_S3_ENDPOINT":          "http://127.0.0.1:1",
		"AMPLOP_S3_ACCESS_KEY_ID":     "test-key-id",
		"AMPLOP_S3_SECRET_ACCESS_KEY": "test-secret-access-key",
		"AMPLOP_SETUP_TOKEN":          "",
		"AMPLOP_TRUSTED_PROXIES":      "",
		"AMPLOP_GOOGLE_CLIENT_ID":     "",
		"AMPLOP_GOOGLE_CLIENT_SECRET": "",
		"AMPLOP_GOOGLE_BASE_URL":      "",
	} {
		t.Setenv(name, value)
	}
}

func TestExport(t *testing.T) {
	t.Setenv("AMPLOP_ENCRYPTION_KEYS", "invalid")
	t.Setenv("AMPLOP_TRUSTED_PROXIES", "invalid")
	path := filepath.Join(t.TempDir(), "openapi.json")
	require.NoError(t, run(context.Background(), []string{"export", path}, discard))

	got, err := os.ReadFile(path)
	require.NoError(t, err)

	want, err := httpapi.New(discard, httpapi.Services{}).OpenAPI()
	require.NoError(t, err)

	// Strings, not bytes: a mismatch then prints as a text diff.
	assert.Equal(t, string(want), string(got))
}

func TestRunUsage(t *testing.T) {
	cases := [][]string{nil, {"unknown"}, {"serve", "extra"}, {"migrate", "extra"}, {"health", "extra"}, {"worker", "extra"}, {"export"}, {"export", "a", "b"}, {"search"}, {"search", "other"}, {"search", "rebuild", "extra"}}
	for _, args := range cases {
		err := run(context.Background(), args, discard)
		require.ErrorIs(t, err, errUsage, "run(%q)", args)
	}
}

// migrate names the missing setting instead of guessing a database.
func TestMigrateNoURL(t *testing.T) {
	t.Setenv("AMPLOP_ENCRYPTION_KEYS", "invalid")
	t.Setenv("AMPLOP_DATABASE_URL", "")

	err := run(context.Background(), []string{"migrate"}, discard)

	require.ErrorContains(t, err, "AMPLOP_DATABASE_URL")
}

// search rebuild names the missing setting instead of guessing a database.
func TestSearchRebuildNoURL(t *testing.T) {
	t.Setenv("AMPLOP_DATABASE_URL", "")

	err := run(context.Background(), []string{"search", "rebuild"}, discard)

	require.ErrorContains(t, err, "AMPLOP_DATABASE_URL")
}

// serve names the missing setting before touching a database or a port.
func TestServeNoURL(t *testing.T) {
	t.Setenv("AMPLOP_ENCRYPTION_KEYS", "1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	t.Setenv("AMPLOP_PUBLIC_URL", "https://mail.example.com")
	t.Setenv("AMPLOP_S3_ENDPOINT", "http://127.0.0.1:1")
	t.Setenv("AMPLOP_S3_ACCESS_KEY_ID", "test-key-id")
	t.Setenv("AMPLOP_S3_SECRET_ACCESS_KEY", "test-secret-access-key")
	t.Setenv("AMPLOP_DATABASE_URL", "")
	t.Setenv("AMPLOP_SETUP_TOKEN", "")
	t.Setenv("AMPLOP_TRUSTED_PROXIES", "")

	err := run(context.Background(), []string{"serve"}, discard)

	require.ErrorContains(t, err, "AMPLOP_DATABASE_URL")
}

// serve names a missing search index setting before touching a database
// or a port.
func TestServeNoSearchURL(t *testing.T) {
	t.Setenv("AMPLOP_ENCRYPTION_KEYS", "1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	t.Setenv("AMPLOP_PUBLIC_URL", "https://mail.example.com")
	t.Setenv("AMPLOP_S3_ENDPOINT", "http://127.0.0.1:1")
	t.Setenv("AMPLOP_S3_ACCESS_KEY_ID", "test-key-id")
	t.Setenv("AMPLOP_S3_SECRET_ACCESS_KEY", "test-secret-access-key")
	t.Setenv("AMPLOP_DATABASE_URL", "postgres://amplop@127.0.0.1:1/amplop")
	t.Setenv("AMPLOP_MEILISEARCH_URL", "")
	t.Setenv("AMPLOP_SETUP_TOKEN", "")
	t.Setenv("AMPLOP_TRUSTED_PROXIES", "")

	err := run(context.Background(), []string{"serve"}, discard)

	require.ErrorContains(t, err, "AMPLOP_MEILISEARCH_URL")
}

// Bad proxy settings stop serve before opening a database or listener.
func TestServeBadTrustedProxies(t *testing.T) {
	t.Setenv("AMPLOP_HTTP_ADDR", "")
	t.Setenv("AMPLOP_DATABASE_URL", "")
	t.Setenv("AMPLOP_SETUP_TOKEN", "")
	t.Setenv("AMPLOP_TRUSTED_PROXIES", "invalid")

	err := run(context.Background(), []string{"serve"}, discard)

	require.ErrorContains(t, err, "AMPLOP_TRUSTED_PROXIES")
}

// An invalid setup token stops serve before it needs a database or a port.
func TestServeShortSetupToken(t *testing.T) {
	const token = "short-test-setup-token"
	t.Setenv("AMPLOP_HTTP_ADDR", "")
	t.Setenv("AMPLOP_DATABASE_URL", "")
	t.Setenv("AMPLOP_SETUP_TOKEN", token)

	err := run(context.Background(), []string{"serve"}, discard)

	require.ErrorContains(t, err, "AMPLOP_SETUP_TOKEN")
	assert.NotContains(t, err.Error(), token)
}

// Cancelling the context, as SIGINT or SIGTERM does, stops the server
// cleanly.
func TestListenShutdown(t *testing.T) {
	// Given a server started in the background and answering.
	addr := freeAddr(t)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- listen(ctx, addr, httpapi.New(discard, httpapi.Services{}).Handler(), discard)
	}()

	url := "http://" + addr + "/api/v0/health"
	require.True(t, waitUp(url), "server did not start")

	// When its context is cancelled.
	cancel()

	// Then listen returns without error in time, and the port closes.
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(shutdownTimeout + time.Second):
		require.FailNow(t, "listen did not return after cancel")
	}

	_, err := http.Get(url) //nolint:bodyclose // The request must fail, so no body comes back.
	require.Error(t, err, "server still accepts requests after shutdown")
}

// A busy port fails listen without claiming the server started.
func TestListenBusyPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()

	var out bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&out, nil))
	err = listen(context.Background(), listener.Addr().String(), httpapi.New(discard, httpapi.Services{}).Handler(), logger)
	require.Error(t, err)
	assert.Empty(t, out.String(), "listen logged before failing")
}

// freeAddr returns a loopback address with a port nothing listens on.
func freeAddr(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()

	return listener.Addr().String()
}

func waitUp(url string) bool {
	for range 50 {
		response, err := http.Get(url)
		if err == nil {
			response.Body.Close()
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// Missing or malformed keys stop serve before database or listener startup.
func TestServeEncryptionKeys(t *testing.T) {
	for _, value := range []string{"", "invalid-private-key"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("AMPLOP_HTTP_ADDR", "")
			t.Setenv("AMPLOP_SETUP_TOKEN", "")
			t.Setenv("AMPLOP_TRUSTED_PROXIES", "")
			t.Setenv("AMPLOP_PUBLIC_URL", "https://mail.example.com")
			t.Setenv("AMPLOP_DATABASE_URL", "")
			t.Setenv("AMPLOP_ENCRYPTION_KEYS", value)
			err := run(context.Background(), []string{"serve"}, discard)
			require.ErrorContains(t, err, "AMPLOP_ENCRYPTION_KEYS")
			if value != "" {
				assert.NotContains(t, err.Error(), value)
			}
		})
	}
}

// A missing or unusable public URL stops serve before database or listener
// startup.
func TestServePublicURL(t *testing.T) {
	for _, value := range []string{"", "http://mail.example.com", "https://mail.example.com/amplop"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("AMPLOP_HTTP_ADDR", "")
			t.Setenv("AMPLOP_SETUP_TOKEN", "")
			t.Setenv("AMPLOP_TRUSTED_PROXIES", "")
			t.Setenv("AMPLOP_DATABASE_URL", "")
			t.Setenv("AMPLOP_ENCRYPTION_KEYS", "1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
			t.Setenv("AMPLOP_PUBLIC_URL", value)

			err := run(context.Background(), []string{"serve"}, discard)
			require.ErrorContains(t, err, "AMPLOP_PUBLIC_URL")
		})
	}
}
