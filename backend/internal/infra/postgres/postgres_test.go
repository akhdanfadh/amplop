package postgres

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// Without connect_timeout, pgx waits forever for a server that accepts the
// connection but never answers; [Open] must give up on its own. A URL value
// still wins.
func TestPoolConfigTimeout(t *testing.T) {
	cases := []struct {
		url  string
		want time.Duration
	}{
		{"postgres://u@db/amplop", defaultConnectTimeout},
		{"postgres://u@db/amplop?connect_timeout=2", 2 * time.Second},
	}

	for _, c := range cases {
		cfg, err := poolConfig(Settings{URL: c.url}, "amplop test")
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
		"URL":                    {"postgres://u@db/amplop", "amplop worker w.1"},
		"URL ending its query":   {"postgresql://u@db/amplop?sslmode=disable&", "amplop worker w.1"},
		"keyword/value":          {"host=db user=u dbname=amplop", "amplop worker w.1"},
		"named in the URL":       {"postgres://u@db/amplop?application_name=mail+jobs", "mail+jobs"},
		"named in keyword/value": {"host=db application_name='mail jobs'", "mail jobs"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			cfg, err := poolConfig(Settings{URL: c.url}, "amplop worker w.1")
			require.NoError(t, err)

			assert.Equal(t, c.want, cfg.ConnConfig.RuntimeParams["application_name"])
		})
	}
}

// A name set in PGAPPNAME is the operator's too.
func TestPoolConfigNameEnvironment(t *testing.T) {
	t.Setenv("PGAPPNAME", "mail-jobs")

	cfg, err := poolConfig(Settings{URL: "postgres://u@db/amplop"}, "amplop api")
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
		"default":               {"postgres://u@db/amplop", 3},
		"URL sets it":           {"postgres://u@db/amplop?pool_max_conns=10", 10},
		"keyword/value sets it": {"host=db user=u dbname=amplop pool_max_conns=10", 10},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			cfg, err := sizedPoolConfig(Settings{URL: c.url}, "amplop api", 3)
			require.NoError(t, err)

			assert.Equal(t, c.want, cfg.MaxConns)
		})
	}
}

// Every key amplop allows in an address is read, in the URL form and the
// keyword form, so a pgx upgrade that drops one, or a key added to the
// list without a test value, fails here. pgx sends a key it does not read
// to the server as a session setting, so a dropped key shows in
// RuntimeParams instead of failing the parse.
func TestPoolConfigKeys(t *testing.T) {
	certFile, keyFile := clientCertificate(t)
	services := filepath.Join(t.TempDir(), "services.conf")
	require.NoError(t, os.WriteFile(services, []byte("[amplop]\nhost=db\n"), 0o600))
	values := map[string]string{
		"host": "db", "port": "5432", "dbname": "amplop", "user": "u",
		"passfile": filepath.Join(t.TempDir(), "missing"), "connect_timeout": "2",
		"sslmode": "disable", "sslkey": keyFile, "sslcert": certFile, "sslcertmode": "allow",
		"sslrootcert": certFile, "sslnegotiation": "postgres", "sslsni": "1",
		"krbspn": "postgres/db", "krbsrvname": "postgres", "target_session_attrs": "any",
		"service": "amplop", "servicefile": services,
		"min_protocol_version": "3.0", "max_protocol_version": "3.0",
		"channel_binding": "prefer", "require_auth": "scram-sha-256",
		"application_name": "mail", "options": "-csearch_path=mail",
		"default_query_exec_mode": "exec", "statement_cache_capacity": "8", "description_cache_capacity": "8",
		"pool_max_conns": "4", "pool_min_conns": "0", "pool_min_idle_conns": "0",
		"pool_max_conn_lifetime": "1h", "pool_max_conn_idle_time": "1m", "pool_health_check_period": "1m",
		"pool_max_conn_lifetime_jitter": "1s", "pool_ping_timeout": "1s",
	}
	// pgx reads a client key only with its certificate, and a service only
	// from a file.
	companions := map[string]string{"sslkey": "sslcert", "sslcert": "sslkey", "service": "servicefile"}
	// The two keys pgx reads and then sends as session settings.
	sessionKeys := []string{"application_name", "options"}
	for _, key := range allowedKeys {
		require.Contains(t, values, key, "no test value for %s", key)
		keys := []string{key}
		if companion, ok := companions[key]; ok {
			keys = append(keys, companion)
		}
		query := url.Values{}
		keyword := "host=db user=u dbname=amplop"
		for _, k := range keys {
			query.Set(k, values[k])
			keyword += " " + k + "='" + values[k] + "'"
		}
		forms := map[string]string{"URL": "postgres://u@db/amplop?" + query.Encode(), "keyword": keyword}
		for form, address := range forms {
			t.Run(key+"/"+form, func(t *testing.T) {
				cfg, err := poolConfig(Settings{URL: address}, "amplop test")

				require.NoError(t, err)
				if !slices.Contains(sessionKeys, key) {
					assert.NotContains(t, cfg.ConnConfig.RuntimeParams, key)
				}
			})
		}
	}
}

// clientCertificate writes a self-signed certificate and its key in PEM
// files and returns their paths.
func clientCertificate(t *testing.T) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: microtime.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)

	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "client.crt"), filepath.Join(dir, "client.key")
	require.NoError(t, os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	require.NoError(t, os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600))
	return certFile, keyFile
}

// openers are the two ways to open the database for use, by the pool each
// gives.
var openers = map[string]func(context.Context, Settings, string) (*pgxpool.Pool, error){
	"amplop's pool": Open,
	"DBOS's pool": func(ctx context.Context, settings Settings, name string) (*pgxpool.Pool, error) {
		return OpenDBOS(ctx, settings, name, 1)
	},
}

// Neither pool opens on an address that holds a password, even when no
// settings check ran before, e.g. a caller that builds the settings itself,
// and the error holds no part of the password.
func TestOpenURLPassword(t *testing.T) {
	address := strings.Replace(postgrestest.Address(postgrestest.Empty(t)), "@", ":"+postgrestest.Password()+"@", 1)
	for name, open := range openers {
		t.Run(name+" refuses the address", func(t *testing.T) {
			// When
			_, err := open(t.Context(), Settings{URL: address}, "amplop test")

			// Then
			require.ErrorIs(t, err, ErrURLPassword)
			assert.NotContains(t, err.Error(), postgrestest.Password())
		})
	}
}

// The password in the settings signs in and a wrong one fails. With the
// setting empty, PGPASSWORD signs in, and nothing else gives a password:
// the test kit sets none.
func TestOpenPassword(t *testing.T) {
	address := postgrestest.Address(postgrestest.Migrated(t))
	cases := map[string]struct {
		setting, environment string
		signsIn              bool
	}{
		"setting":       {postgrestest.Password(), "", true},
		"wrong setting": {"wrong", postgrestest.Password(), false},
		"PGPASSWORD":    {"", postgrestest.Password(), true},
		"neither":       {"", "", false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("PGPASSWORD", c.environment)

			pool, err := Open(t.Context(), Settings{URL: address, Password: sensitive.NewText(c.setting)}, "amplop test")

			if !c.signsIn {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			pool.Close()
		})
	}
}

// A PostgreSQL setting goes in the address's options, where the server
// applies it to every connection, e.g. to keep amplop's tables in a schema of
// their own; a bare one is refused (config's TestParseBadDatabaseURL).
func TestOpenOptions(t *testing.T) {
	// Given amplop's tables in the schema mail. A space is %20 in a URL: pgx
	// keeps a + as it is.
	url := postgrestest.Empty(t) + "&options=-c%20search_path%3Dmail"
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	_, err = conn.Exec(t.Context(), "CREATE SCHEMA mail")
	require.NoError(t, err)
	require.NoError(t, Migrate(t.Context(), databaseSettings(url), nil, discard))

	// When
	pool, err := Open(t.Context(), databaseSettings(url), "amplop test")

	// Then
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	var searchPath string
	require.NoError(t, pool.QueryRow(t.Context(), "SHOW search_path").Scan(&searchPath))
	assert.Equal(t, "mail", searchPath)
}

// The pools DBOS runs on end a transaction left idle for a minute, as
// DBOS's own connections do, unless the operator gave the setting a
// non-zero value; amplop's own pool keeps PostgreSQL's default, off.
func TestOpenIdleTxTimeout(t *testing.T) {
	address := postgrestest.Address(postgrestest.Migrated(t))
	operator := address + "&options=-c%20idle_in_transaction_session_timeout%3D5min"
	openDBOS := openers["DBOS's pool"]
	cases := map[string]struct {
		open    func(context.Context, Settings, string) (*pgxpool.Pool, error)
		address string
		want    string
	}{
		"DBOS's pool":                 {openDBOS, address, "1min"},
		"DBOS's pool, operator value": {openDBOS, operator, "5min"},
		"amplop's pool":               {Open, address, "0"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			pool, err := c.open(t.Context(), Settings{URL: c.address, Password: sensitive.NewText(postgrestest.Password())}, "amplop test")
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
			pool, err := Open(ctx, Settings{URL: url}, "amplop test")
			if err == nil {
				pool.Close()
			}
			return err
		}},
		{"Migrate", func(ctx context.Context) error { return Migrate(ctx, Settings{URL: url}, nil, discard) }},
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

	return "postgres://amplop@" + listener.Addr().String() + "/amplop?sslmode=disable"
}
