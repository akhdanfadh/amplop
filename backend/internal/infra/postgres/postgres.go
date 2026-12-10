package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// defaultConnectTimeout bounds each new connection unless the URL sets
// connect_timeout. pgx has no default, so a silent host would hang it.
const defaultConnectTimeout = 5 * time.Second

// maxConnsParam is pgxpool's URL parameter for a pool's size.
const maxConnsParam = "pool_max_conns"

// idleTxTimeout is the value of DBOS's
// idle_in_transaction_session_timeout, which [OpenDBOS] gives each
// connection of the pools DBOS runs on.
const idleTxTimeout = "1min"

// Open connects to url and checks that the database answers, so a wrong
// URL fails at startup instead of on the first request. Its connections
// show as name in PostgreSQL's pg_stat_activity, unless url or PGAPPNAME
// names them already. Each connection also refuses Go's zero time given
// for a timestamptz value.
func Open(ctx context.Context, url, name string) (*pgxpool.Pool, error) {
	cfg, err := poolConfig(url, name)
	if err != nil {
		return nil, err
	}
	return open(ctx, cfg, refuseZeroTime)
}

// OpenDBOS is [Open] for a pool DBOS runs on, of at most size
// connections, unless url sets pool_max_conns, which then sizes it as it
// sizes every pool. Each connection's idle_in_transaction_session_timeout
// is one minute, as on the connections DBOS opens itself, unless the
// server already gives it a non-zero value.
func OpenDBOS(ctx context.Context, url, name string, size int32) (*pgxpool.Pool, error) {
	cfg, err := sizedPoolConfig(url, name, size)
	if err != nil {
		return nil, err
	}
	return open(ctx, cfg, prepareDBOSConn)
}

// prepareDBOSConn prepares conn as [refuseZeroTime] does, then gives it
// DBOS's idle_in_transaction_session_timeout when the server gives it
// none.
//
// DESIGN: DBOS sets the limit "so a connection stranded mid-transaction
// by a crashed process releases its locks" (docs.dbos.dev, Go
// configuration reference), only on connections it opens itself. A SET
// after connecting, not a startup parameter, passes a pooler such as
// PgBouncer, which refuses an untracked startup parameter. PostgreSQL
// reads 0 as off, so an operator's own non-zero value wins and an
// operator's 0 does not.
func prepareDBOSConn(ctx context.Context, conn *pgx.Conn) error {
	if err := refuseZeroTime(ctx, conn); err != nil {
		return err
	}

	// One round trip: set_config runs only when the current value is 0.
	_, err := conn.Exec(ctx, `SELECT set_config('idle_in_transaction_session_timeout', $1, false)
		WHERE current_setting('idle_in_transaction_session_timeout') = '0'`, idleTxTimeout)
	return err
}

// open opens the pool cfg describes, with prepare run on each new
// connection, and checks that the database answers.
func open(ctx context.Context, cfg *pgxpool.Config, prepare func(context.Context, *pgx.Conn) error) (*pgxpool.Pool, error) {
	cfg.AfterConnect = prepare

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}

	return pool, nil
}

// poolConfig parses url into the pool's settings, naming its connections
// name unless url or PGAPPNAME names them already.
func poolConfig(url, name string) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}

	if cfg.ConnConfig.ConnectTimeout == 0 {
		cfg.ConnConfig.ConnectTimeout = defaultConnectTimeout
	}
	// The operator's own name wins: pgx has read the URL and PGAPPNAME.
	if _, set := cfg.ConnConfig.RuntimeParams["application_name"]; !set {
		cfg.ConnConfig.RuntimeParams["application_name"] = name
	}
	return cfg, nil
}

// sizedPoolConfig is poolConfig with at most size connections, unless url
// sets pool_max_conns.
func sizedPoolConfig(url, name string, size int32) (*pgxpool.Config, error) {
	cfg, err := poolConfig(url, name)
	if err != nil {
		return nil, err
	}

	// pgxpool reads pool_max_conns and drops it, so only pgconn's parse
	// shows whether url set it: pgconn keeps a URL parameter it does not
	// know as a runtime parameter (pgconn.ParseConfig).
	conn, err := pgconn.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	if _, set := conn.RuntimeParams[maxConnsParam]; !set {
		cfg.MaxConns = size
	}
	return cfg, nil
}
