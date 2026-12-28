package dbosutil

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/hashicorp/go-gatedio"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
)

// A client needs the workflow tables amplop migrate creates: without them
// its error names what failed and the tables' version, and neither the error
// nor the client's log, at Debug, holds the database password. No session is
// left: DBOS refuses with no query cut off, which would close the pool's only
// connection by itself, so only closing the pool ends it.
func TestClientNoWorkflowTables(t *testing.T) {
	// Given
	url := withoutWorkflowTables(t)
	logs := gatedio.NewByteBuffer()
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	// When
	_, err := NewClient(t.Context(), databaseSettings(url), "amplop test", logger)

	// Then
	require.ErrorContains(t, err, "open DBOS client: ")
	require.ErrorContains(t, err, "is at schema version 0")
	assert.NotContains(t, err.Error(), postgrestest.Password())
	assert.NotContains(t, logs.String(), postgrestest.Password())
	requireNoSessions(t, url, "amplop test")
}

// A client's own transaction connects as a pool does, so a pool's setting
// in the URL, which PostgreSQL itself does not know, does not stop it.
func TestClientTxPoolSetting(t *testing.T) {
	dbURL, err := url.Parse(postgrestest.Migrated(t))
	require.NoError(t, err)
	query := dbURL.Query()
	query.Set("pool_max_conns", "4")
	dbURL.RawQuery = query.Encode()
	client, err := NewClient(t.Context(), databaseSettings(dbURL.String()), "amplop test", discard)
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
	shutDown, err := NewClient(t.Context(), databaseSettings(url), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(shutDown.pool.Close)
	require.NoError(t, dbos.Shutdown(shutDown.client, stageTimeout))
	assert.NoError(t, shutDown.pool.Ping(t.Context()), "DBOS closed the pool it was given")

	// The client's Close closes it.
	closed, err := NewClient(t.Context(), databaseSettings(url), "amplop test", discard)
	require.NoError(t, err)
	require.NoError(t, closed.Close())
	assert.Error(t, closed.pool.Ping(t.Context()), "the client's pool still answers after Close")
}

// stuckClient is a DBOS client whose shutdown leaves work running, and which
// asks then whether the pool it runs on still answers.
type stuckClient struct {
	dbos.Client
	pool    *pgxpool.Pool
	poolErr error // the pool's answer
}

var errStuck = errors.New("work left running")

func (c *stuckClient) Shutdown(dbos.Client, time.Duration) error {
	c.poolErr = c.pool.Ping(context.Background())
	return errStuck
}

// A DBOS client stops before the pool it runs on closes, and what its shutdown
// says is not lost.
func TestCloseClient(t *testing.T) {
	// Given
	pool, err := postgres.OpenDBOS(t.Context(), databaseSettings(postgrestest.Migrated(t)), "amplop test", clientPoolSize)
	require.NoError(t, err)
	client := &stuckClient{pool: pool}

	// When
	err = closeClient(client, pool)

	// Then
	require.ErrorIs(t, err, errStuck)
	require.NoError(t, client.poolErr, "the pool closed first")
	assert.Error(t, pool.Ping(t.Context()), "the pool still answers")
}

// DBOS's calls on the client run on the client's own pool.
func TestClientUsesPool(t *testing.T) {
	client, err := NewClient(t.Context(), databaseSettings(postgrestest.Migrated(t)), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(func() { client.Close() })
	before := client.pool.Stat().AcquireCount()

	_, err = dbos.ListWorkflows(client.client)

	require.NoError(t, err)
	assert.Greater(t, client.pool.Stat().AcquireCount(), before, "DBOS read through another pool")
}

// A DBOS client that is no context, which [dbos.NewClient]'s signature
// allows, is refused, shut down, and its pool closed.
func TestClientNotScoped(t *testing.T) {
	// Given a DBOS client whose context methods are hidden.
	opened, err := NewClient(t.Context(), databaseSettings(postgrestest.Migrated(t)), "amplop test", discard)
	require.NoError(t, err)
	plain := struct{ dbos.Client }{opened.client}

	// When the kit's client is built on it.
	_, err = newClient(plain, opened.pool)

	// Then it is refused, DBOS's shutdown has cancelled its context, and the
	// pool no longer answers.
	require.ErrorIs(t, err, errNotScoped)
	require.ErrorIs(t, opened.client.Err(), context.Canceled, "DBOS's client still runs")
	assert.Error(t, opened.pool.Ping(t.Context()), "the pool still answers")
}
