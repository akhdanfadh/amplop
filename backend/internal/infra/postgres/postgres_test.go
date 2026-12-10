package postgres

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
)

// Without connect_timeout, pgx waits forever for a server that accepts the
// connection but never answers; [Open] must give up on its own. A URL value
// still wins.
func TestPoolConfigTimeout(t *testing.T) {
	cases := []struct {
		url  string
		want time.Duration
	}{
		{"postgres://u:p@db/amplop", defaultConnectTimeout},
		{"postgres://u:p@db/amplop?connect_timeout=2", 2 * time.Second},
	}

	for _, c := range cases {
		cfg, err := poolConfig(c.url, "amplop test")
		require.NoError(t, err)

		assert.Equal(t, c.want, cfg.ConnConfig.ConnectTimeout, c.url)
	}
}

// A process's connections carry its name in pg_stat_activity, in either
// form of URL pgx reads, unless the operator named them in the URL.
func TestPoolConfigName(t *testing.T) {
	// pgx names the connections after it, ahead of amplop.
	t.Setenv("PGAPPNAME", "")
	cases := map[string]struct{ url, want string }{
		"URL":                    {"postgres://u:p@db/amplop", "amplop worker w.1"},
		"URL ending its query":   {"postgresql://u:p@db/amplop?sslmode=disable&", "amplop worker w.1"},
		"keyword/value":          {"host=db user=u dbname=amplop", "amplop worker w.1"},
		"named in the URL":       {"postgres://u:p@db/amplop?application_name=mail+jobs", "mail+jobs"},
		"named in keyword/value": {"host=db application_name='mail jobs'", "mail jobs"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			cfg, err := poolConfig(c.url, "amplop worker w.1")
			require.NoError(t, err)

			assert.Equal(t, c.want, cfg.ConnConfig.RuntimeParams["application_name"])
		})
	}
}

// A name set in PGAPPNAME is the operator's too.
func TestPoolConfigNameEnvironment(t *testing.T) {
	t.Setenv("PGAPPNAME", "mail-jobs")

	cfg, err := poolConfig("postgres://u:p@db/amplop", "amplop api")
	require.NoError(t, err)

	assert.Equal(t, "mail-jobs", cfg.ConnConfig.RuntimeParams["application_name"])
}

// A sized pool holds the size it is given, unless the URL sets
// pool_max_conns, in URL or keyword/value form.
func TestPoolConfigSize(t *testing.T) {
	cases := map[string]struct {
		url  string
		want int32
	}{
		"default":               {"postgres://u:p@db/amplop", 3},
		"URL sets it":           {"postgres://u:p@db/amplop?pool_max_conns=10", 10},
		"keyword/value sets it": {"host=db user=u dbname=amplop pool_max_conns=10", 10},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			cfg, err := sizedPoolConfig(c.url, "amplop api", 3)
			require.NoError(t, err)

			assert.Equal(t, c.want, cfg.MaxConns)
		})
	}
}

// The pools DBOS runs on end a transaction left idle for a minute, as
// DBOS's own connections do, unless the operator gave the setting a
// non-zero value; amplop's own pool keeps PostgreSQL's default, off.
func TestOpenIdleTxTimeout(t *testing.T) {
	url := postgrestest.Empty(t)
	operator := url + "&options=-c%20idle_in_transaction_session_timeout%3D5min"
	openDBOS := func(ctx context.Context, url, name string) (*pgxpool.Pool, error) {
		return OpenDBOS(ctx, url, name, 1)
	}
	cases := map[string]struct {
		open func(context.Context, string, string) (*pgxpool.Pool, error)
		url  string
		want string
	}{
		"DBOS's pool":                 {openDBOS, url, "1min"},
		"DBOS's pool, operator value": {openDBOS, operator, "5min"},
		"amplop's pool":               {Open, url, "0"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			pool, err := c.open(t.Context(), c.url, "amplop test")
			require.NoError(t, err)
			t.Cleanup(pool.Close)

			var timeout string
			require.NoError(t, pool.QueryRow(t.Context(), "SHOW idle_in_transaction_session_timeout").Scan(&timeout))

			assert.Equal(t, c.want, timeout)
		})
	}
}

// A host that accepts connections but never answers, e.g. behind a broken
// firewall, must not hang startup or migrate: both give up on their own,
// before ctx ends.
func TestConnectTimeout(t *testing.T) {
	url := silentServer(t)
	cases := []struct {
		name    string
		connect func(ctx context.Context) error
	}{
		{"Open", func(ctx context.Context) error {
			pool, err := Open(ctx, url, "amplop test")
			if err == nil {
				pool.Close()
			}
			return err
		}},
		{"Migrate", func(ctx context.Context) error { return Migrate(ctx, url, discard) }},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), 2*defaultConnectTimeout)
			defer cancel()

			start := microtime.Now()
			err := c.connect(ctx)

			require.Error(t, err)
			require.NoError(t, ctx.Err(), "gave up only when ctx ended, after %v", time.Since(start))
		})
	}
}

// silentServer accepts TCP connections and never answers. It returns a URL
// without connect_timeout.
func silentServer(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	var mu sync.Mutex
	var conns []net.Conn
	t.Cleanup(func() {
		listener.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range conns {
			conn.Close()
		}
	})

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
		}
	}()

	return "postgres://amplop:secret@" + listener.Addr().String() + "/amplop?sslmode=disable"
}
