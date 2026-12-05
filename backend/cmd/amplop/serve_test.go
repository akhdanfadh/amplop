package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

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
	startCommand(t, "serve", addr)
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
		// pgx names the connections after it, ahead of amplop.
		"PGAPPNAME": "",
	} {
		t.Setenv(name, value)
	}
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

// serve fails on a busy address before it opens the database or logs a
// start.
func TestServeBusyPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { listener.Close() })
	setServeEnv(t, listener.Addr().String(), "postgres://u:p@127.0.0.1:1/amplop")
	var out bytes.Buffer

	err = run(t.Context(), []string{"serve"}, slog.New(slog.NewTextHandler(&out, nil)))

	require.ErrorIs(t, err, syscall.EADDRINUSE)
	assert.Empty(t, out.String())
}

// serve names its own connections "amplop serve" in pg_stat_activity, so
// an operator tells them from the worker's, unless the database URL names
// them itself.
func TestServeApplicationName(t *testing.T) {
	cases := map[string]struct{ query, want, not string }{
		"default":        {"", "amplop serve", ""},
		"set in the URL": {"&application_name=mail-api", "mail-api", "amplop serve"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			// Given serve running on a database whose URL may name its
			// connections.
			addr, url := freeAddr(t), postgrestest.Migrated(t)
			setServeEnv(t, addr, url+c.query)
			startServe(t, addr)

			// When the database lists its sessions.
			names := applicationNames(t, url)

			// Then serve's own connections carry the name.
			assert.Contains(t, names, c.want)
			if c.not != "" {
				assert.NotContains(t, names, c.not)
			}
		})
	}
}
