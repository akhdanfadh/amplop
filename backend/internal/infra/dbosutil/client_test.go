package dbosutil

import (
	"log/slog"
	"net/url"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/hashicorp/go-gatedio"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

// A client needs the workflow tables amplop migrate creates.
func TestClientUnmigrated(t *testing.T) {
	_, err := NewClient(t.Context(), postgrestest.Empty(t), "amplop test", discard)

	require.ErrorContains(t, err, "is at schema version 0")
}

// A client's own transaction connects as a pool does, so a pool's setting
// in the URL, which PostgreSQL itself does not know, does not stop it.
func TestClientTxPoolSetting(t *testing.T) {
	dbURL, err := url.Parse(postgrestest.Migrated(t))
	require.NoError(t, err)
	query := dbURL.Query()
	query.Set("pool_max_conns", "4")
	dbURL.RawQuery = query.Encode()
	client, err := NewClient(t.Context(), dbURL.String(), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(func() { client.Close() })

	err = client.Tx(t.Context(), func(pgx.Tx) error { return nil })

	require.NoError(t, err)
}

// DBOS's shutdown leaves the pool it was given open, and the client's
// Close then closes it.
func TestClientClosesPool(t *testing.T) {
	url := postgrestest.Migrated(t)

	// DBOS's shutdown alone leaves the pool answering.
	shutDown, err := NewClient(t.Context(), url, "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(shutDown.pool.Close)
	require.NoError(t, dbos.Shutdown(shutDown.client, stageTimeout))
	assert.NoError(t, shutDown.pool.Ping(t.Context()), "DBOS closed the pool it was given")

	// The client's Close closes it.
	closed, err := NewClient(t.Context(), url, "amplop test", discard)
	require.NoError(t, err)
	require.NoError(t, closed.Close())
	assert.Error(t, closed.pool.Ping(t.Context()), "the client's pool still answers after Close")
}

// DBOS's calls on the client run on the client's own pool.
func TestClientUsesPool(t *testing.T) {
	client, err := NewClient(t.Context(), postgrestest.Migrated(t), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(func() { client.Close() })
	before := client.pool.Stat().AcquireCount()

	_, err = dbos.ListWorkflows(client.client)

	require.NoError(t, err)
	assert.Greater(t, client.pool.Stat().AcquireCount(), before, "DBOS read through another pool")
}

// A password given as a URL query parameter never reaches the client's
// log, though DBOS logs the URL it reads back from the pool.
func TestClientURLNotLogged(t *testing.T) {
	dbURL, err := url.Parse(postgrestest.Migrated(t))
	require.NoError(t, err)
	password, _ := dbURL.User.Password()
	dbURL.User = url.User(dbURL.User.Username())
	query := dbURL.Query()
	query.Set("password", password)
	dbURL.RawQuery = query.Encode()
	logs := gatedio.NewByteBuffer()
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	client, err := NewClient(t.Context(), dbURL.String(), "amplop test", logger)
	require.NoError(t, err)
	t.Cleanup(func() { client.Close() })

	assert.NotContains(t, logs.String(), "password="+password)
}
