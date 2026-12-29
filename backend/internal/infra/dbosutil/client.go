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

	"amplop/internal/infra/postgres"
)

// clientPoolSize is the size of the DBOS client's pool, unless the address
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
	// client is DBOS's client as a context, which [Client.Scoped] derives
	// from.
	client dbos.Context
	// pool is the client's own, which [Client.Close] closes, and whose
	// settings the transactions the client opens itself connect with. It is
	// nil on the update's session ([RestoreSteps]).
	pool *pgxpool.Pool
}

// NewClient opens a DBOS client on the database settings names, without
// migrating it, on a pool of its own whose connections show as name in
// PostgreSQL's pg_stat_activity, and logs to logger. It returns an error
// if [postgres.OpenDBOS] refuses the address or the database, the database
// does not answer, the workflow tables are missing or older than the SDK
// needs, which amplop migrate fixes, or DBOS's client cannot take a deadline.
// ctx's end stops only the opening: a client NewClient has returned stops
// only through [Client.Close].
func NewClient(ctx context.Context, settings postgres.Settings, name string, logger *slog.Logger) (*Client, error) {
	// 1. Open the pool as amplop opens its others.
	pool, err := postgres.OpenDBOS(ctx, settings, name, clientPoolSize)
	if err != nil {
		return nil, err
	}

	// 2. Open the DBOS client on it.
	var client dbos.Client
	err = openTied(ctx, func(opening context.Context) (err error) {
		client, err = dbos.NewClient(opening, dbos.ClientConfig{
			SystemDBPool: pool,
			AppName:      AppName,
			Logger:       logger,
		})
		return err
	})
	if err == nil {
		return newClient(client, pool)
	}
	err = fmt.Errorf("open DBOS client: %w", err)
	if client == nil {
		pool.Close()
		return nil, err
	}
	// It opened just as ctx ended.
	return nil, errors.Join(err, closeClient(client, pool))
}

// closeClient shuts DBOS's client down, waiting up to stageTimeout for each
// stage, then closes pool, which it runs on, and returns DBOS's error.
func closeClient(client dbos.Client, pool *pgxpool.Pool) error {
	err := dbos.Shutdown(client, stageTimeout)
	// DBOS closes only a pool it created: "a pool you supplied
	// (SystemDBPool or SQLiteSystemDB) is yours to close after Shutdown
	// returns" (docs.dbos.dev, Go reference, Shutdown), since v1.9.0
	// ("Shutdown no longer closes a connection pool you supplied").
	pool.Close()
	return err
}

// newClient returns the kit's client on DBOS's client and its pool. It
// returns an error, with both closed, if DBOS's client cannot take a
// deadline, which an SDK upgrade may cause.
//
// DESIGN: the check runs once, as the client opens, so amplop does not start
// on such an SDK, rather than fail at the first call that needs a deadline.
func newClient(client dbos.Client, pool *pgxpool.Pool) (*Client, error) {
	// NOTE: dbos.Client has no way to derive a context; the client
	// dbos.NewClient returns is a dbos.Context, which has (v1.11.0).
	scoped, ok := client.(dbos.Context)
	if !ok {
		return nil, errors.Join(errNotScoped, closeClient(client, pool))
	}
	return &Client{client: scoped, pool: pool}, nil
}

// errNotScoped means the DBOS client cannot take a deadline.
var errNotScoped = errors.New("DBOS client cannot take a deadline")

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
// when done.
//
// DESIGN: DBOS's calls run with its own context, not the one given, so a
// call that must stop with its caller takes this copy: a stalled read
// must not outlive a request.
func (c *Client) Scoped(ctx context.Context, limit time.Duration) (dbos.Context, context.CancelFunc) {
	scoped, cancel := dbos.WithTimeout(c.client, limit)
	stop := context.AfterFunc(ctx, cancel)
	return scoped, func() {
		stop()
		cancel()
	}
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
	if c.pool == nil {
		return errOnUpdate
	}
	// The pool's connection settings, password included, not pgx.Connect's,
	// for the reason postgres.HoldLock gives.
	conn, err := pgx.ConnectConfig(ctx, c.pool.Config().ConnConfig) //nolint:forbidigo // The client's pool, whose settings these are, was opened with the check.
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

// errOnUpdate means a step after a restore asked for a transaction of its
// own, on a connection that does not hold the update's lock.
var errOnUpdate = errors.New("a step after a restore saves its jobs in the transaction it is handed")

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
// through Exec, Query, or QueryRow (v1.11.0), which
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
	return closeClient(c.client, c.pool)
}
