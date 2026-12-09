package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// defaultConnectTimeout bounds each new connection unless the URL sets
// connect_timeout. pgx has no default, so a silent host would hang it.
const defaultConnectTimeout = 5 * time.Second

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

	// AfterConnect holds one function: a later hook must call
	// refuseZeroTime itself.
	cfg.AfterConnect = refuseZeroTime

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
