package dbosutil

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"amplop/internal/infra/logging"
	"amplop/internal/infra/postgres"
)

// clientPoolSize is the size of the DBOS client's pool, unless the URL
// sets pool_max_conns.
//
// DESIGN: the client takes a connection only for a call amplop makes on
// it, e.g. to save a job or read a run's status ([dbos.Client]), and
// holds it for that call alone, so a small pool serves.
const clientPoolSize = 4

// Client saves workflows for a worker to run, e.g. in a caller's
// transaction from amplop recover-admin, a request, or a worker's own
// step, whose workflow context DBOS refuses in a caller's transaction. Each
// area's jobs package wraps it in its own client.
type Client struct {
	client dbos.Client
	// pool is the client's own, which [Client.Close] closes.
	pool *pgxpool.Pool
	// url is the database's, for the transactions the client opens itself.
	url string
}

// NewClient opens a DBOS client on the database at url, without migrating
// it, on a pool of its own whose connections show as name in PostgreSQL's
// pg_stat_activity, and logs to logger. It returns an error if url is
// malformed, the database does not answer, or the workflow tables are
// missing or older than the SDK needs, which amplop migrate fixes.
func NewClient(ctx context.Context, url, name string, logger *slog.Logger) (*Client, error) {
	// 1. Open the pool as amplop opens its others. pgx's errors hide the
	// URL's password.
	pool, err := postgres.OpenSized(ctx, url, name, clientPoolSize)
	if err != nil {
		return nil, err
	}

	// 2. Open the DBOS client on it.
	client, err := dbos.NewClient(ctx, dbos.ClientConfig{
		SystemDBPool: pool,
		AppName:      AppName,
		// DBOS logs the URL it reads back from the pool, hiding only a
		// password written before the host.
		Logger: logging.WithoutAttrs(logger, "database_url"),
	})
	if err != nil {
		pool.Close()
		return nil, err
	}
	return &Client{client: client, pool: pool, url: url}, nil
}

// DBOS returns DBOS's client, e.g. for [dbos.Enqueue].
func (c *Client) DBOS() dbos.Client {
	return c.client
}

// InTx returns the options that save an enqueued workflow in tx, so it
// commits or rolls back with tx, with statements that cancelling ctx
// stops, under the application version a worker resumes.
func InTx(ctx context.Context, tx pgx.Tx) []dbos.EnqueueOption {
	return []dbos.EnqueueOption{
		dbos.WithEnqueueTransaction(callerTx{Tx: tx, ctx: ctx}),
		// A worker resumes and dequeues only work of its own version.
		dbos.WithEnqueueApplicationVersion(applicationVersion),
	}
}

// Scoped returns a copy of DBOS's context that ends after limit or once
// ctx ends, and the function that releases it, which the caller calls
// when done. It returns an error if the DBOS client cannot take a
// deadline, which an SDK upgrade may cause.
//
// DESIGN: DBOS's calls run with its own context, not the one given, so a
// call that must stop with its caller takes this copy: a stalled read
// must not outlive a request.
func (c *Client) Scoped(ctx context.Context, limit time.Duration) (dbos.Context, context.CancelFunc, error) {
	// NOTE: dbos.Client has no way to derive a context; the client
	// dbos.NewClient returns is a dbos.Context, which has (v1.10.0).
	// TestClientScoped checks it on each upgrade.
	scoped, ok := c.client.(dbos.Context)
	if !ok {
		return nil, nil, errNotScoped
	}
	scoped, cancel := dbos.WithTimeout(scoped, limit)
	stop := context.AfterFunc(ctx, cancel)
	return scoped, func() {
		stop()
		cancel()
	}, nil
}

// Tx runs enqueue in a transaction on a connection of its own to the
// client's database, all with ctx, and commits it. It returns the
// connection's, the transaction's, or enqueue's error, after which nothing
// is saved unless the commit itself was cut short.
//
// DESIGN: ctx's end stops the transaction even while a lock elsewhere
// holds an insert, as callerTx explains; DBOS's own transaction would wait
// for the lock however long it is held.
func (c *Client) Tx(ctx context.Context, enqueue func(pgx.Tx) error) error {
	// The pool's connection settings, not pgx.Connect's, for the reason
	// postgres.HoldLock gives.
	cfg, err := pgxpool.ParseConfig(c.url)
	if err != nil {
		return err
	}
	conn, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer func() {
		// Not ctx, which may have ended: closing only says goodbye.
		closeCtx, cancel := context.WithTimeout(context.Background(), stageTimeout)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	if err := enqueue(tx); err != nil {
		// The connection closes next, which rolls back whatever is left.
		return err
	}
	return tx.Commit(ctx)
}

// errNotScoped means the DBOS client cannot take a deadline, which an SDK
// upgrade may cause.
var errNotScoped = errors.New("DBOS client cannot take a deadline")

// callerTx is a transaction whose statements run with ctx, whatever context
// they are given.
//
// NOTE: DBOS runs an enqueue's statements in the caller's transaction with
// a context that cannot be cancelled, so a lock held elsewhere, e.g. by a
// migration, would hold an interrupted command, and its database close,
// until released. With the caller's transaction DBOS neither retries nor
// commits, so a cancelled statement just fails the enqueue and the
// transaction rolls back. DBOS documents neither the uncancellable context
// nor a way around it: this relies on its adapter running every statement
// through Exec, Query, or QueryRow (v1.10.0), which
// TestClientRecoveryCancelled and TestClientRebuildCancelled check on each
// upgrade.
type callerTx struct {
	pgx.Tx
	ctx context.Context
}

func (t callerTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return t.Tx.Exec(t.ctx, sql, args...)
}

func (t callerTx) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	return t.Tx.Query(t.ctx, sql, args...)
}

func (t callerTx) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	return t.Tx.QueryRow(t.ctx, sql, args...)
}

// Close stops the client, waiting up to stageTimeout for each stage, then
// closes its pool, and returns DBOS's error.
func (c *Client) Close() error {
	err := dbos.Shutdown(c.client, stageTimeout)
	// DBOS closes only a pool it created: "a pool you supplied
	// (SystemDBPool or SQLiteSystemDB) is yours to close after Shutdown
	// returns" (docs.dbos.dev, Go reference, Shutdown), since v1.9.0
	// ("Shutdown no longer closes a connection pool you supplied").
	c.pool.Close()
	return err
}
