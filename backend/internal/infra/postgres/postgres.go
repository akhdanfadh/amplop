package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

	"amplop/internal/util/sensitive"
)

// defaultConnectTimeout bounds each new connection unless the URL sets
// connect_timeout. pgx has no default, so a silent host would hang it.
const defaultConnectTimeout = 5 * time.Second

// maxConnsParam is pgxpool's URL parameter for a pool's size.
const maxConnsParam = "pool_max_conns"

// idleTxTimeout is the value of DBOS's
// idle_in_transaction_session_timeout, which [OpenDBOS] and [Migrate] give
// each connection DBOS runs on.
const idleTxTimeout = "1min"

// Settings says where amplop's database is and how to sign in to it.
type Settings struct {
	// URL is the address: a PostgreSQL URL or keyword=value text with
	// only the keys [Validate] allows, so it holds no secret.
	URL string
	// Password is the role's password. Empty leaves it to pgx's own
	// sources: PGPASSWORD, then a password file.
	Password sensitive.Text
	// AllowUnsafeLocale lets [Migrate] accept a locale whose sort order an
	// update can change, which it otherwise refuses. Nothing else reads it.
	AllowUnsafeLocale bool
}

// Errors [Validate] returns. Neither includes the address.
var (
	ErrURLPassword = errors.New("the database address holds a password or sslpassword")
	ErrURLShape    = errors.New("the database address is malformed or has a key pgx does not read, or a file or PG* variable it relies on cannot be read")
)

// allowedKeys are the keys an address may hold: every connection key pgx
// reads ([pgconn.ParseConfig], which follows libpq's list), pgx's own
// ([pgx.ParseConfig]), and pgxpool's ([pgxpool.ParseConfig]), less the
// two that hold a secret, password and sslpassword.
//
// DESIGN: an address is printed by the libraries that read it, each
// hiding a password with its own parser, and those parsers disagree. So
// the address holds no secret at all, and pgx's own parser, the one that
// connects, refuses one. A key pgx learns in a later release is refused
// until it is listed here.
var allowedKeys = []string{
	"host", "port", "dbname", "user", "passfile", "connect_timeout",
	"sslmode", "sslkey", "sslcert", "sslcertmode", "sslrootcert", "sslnegotiation", "sslsni",
	"krbspn", "krbsrvname", "target_session_attrs", "service", "servicefile",
	"min_protocol_version", "max_protocol_version", "channel_binding", "require_auth",
	"application_name", "options",
	"default_query_exec_mode", "statement_cache_capacity", "description_cache_capacity",
	"pool_max_conns", "pool_min_conns", "pool_min_idle_conns", "pool_max_conn_lifetime",
	"pool_max_conn_idle_time", "pool_health_check_period", "pool_max_conn_lifetime_jitter", "pool_ping_timeout",
}

// secretKeys are the keys [allowedKeys] leaves out because they hold a
// secret.
var secretKeys = []string{"password", "sslpassword"}

// Validate checks that url is an address pgx reads with only the keys
// amplop allows, each with a value pgx accepts. It returns
// [ErrURLPassword] if url holds a password or sslpassword, in any
// spelling, or if a misplaced password may be in it: a database name with
// an @, a user name with a :, or a host name with an @. A real database
// name with an @, or a real user name with a :, is refused too. It returns
// [ErrURLShape] if url is otherwise unreadable. It cannot see a password
// that is the whole user name or stands after an @ in it, since a real name
// can look like either.
//
// DESIGN: neither error carries pgx's own text: pgx documents its
// redaction of a password in a parse error as best effort.
func Validate(url string) error {
	_, err := pgconn.ParseConfigWithOptions(url, pgconn.ParseConfigOptions{ConnStringAllowedKeys: allowedKeys})
	if err == nil {
		// pgconn leaves pgx's and pgxpool's keys unread, so only their
		// own parse refuses a bad value, e.g. pool_max_conns=abc.
		cfg, err := pgxpool.ParseConfig(url)
		if err != nil {
			return ErrURLShape
		}
		// A password written before the host but read as something else
		// lands in the database name, which pgx's errors print: pgx ends
		// the user info at a / before the @ (postgres://u:2024/pw@h/db),
		// and takes a URL in dbname as the name where libpq expands it.
		// Each leaves an @ there; a real name with one is rare.
		if strings.Contains(cfg.ConnConfig.Database, "@") {
			return ErrURLPassword
		}
		// A password also stays in the user name, which pgx's errors print,
		// when pgx does not take the colon before it for the end of the name:
		// one written %3A in a URL, and any in the keyword user. A real name
		// with one is rare.
		if strings.Contains(cfg.ConnConfig.User, ":") {
			return ErrURLPassword
		}
		// Written after an @ in place of the colon, it lands in the host,
		// which pgx's errors print too (postgres://u@pw@h/db). No host name
		// holds an @, but the path of a socket's folder may. pgx keeps the
		// hosts after the first in Fallbacks.
		hosts := []string{cfg.ConnConfig.Host}
		for _, fallback := range cfg.ConnConfig.Fallbacks {
			hosts = append(hosts, fallback.Host)
		}
		for _, host := range hosts {
			if strings.Contains(host, "@") && !strings.HasPrefix(host, "/") {
				return ErrURLPassword
			}
		}
		return nil
	}

	// A second parse that also allows the secrets tells a password apart
	// from every other fault without reading pgx's error text.
	withSecrets := slices.Concat(allowedKeys, secretKeys)
	if _, err := pgconn.ParseConfigWithOptions(url, pgconn.ParseConfigOptions{ConnStringAllowedKeys: withSecrets}); err == nil {
		return ErrURLPassword
	}
	return ErrURLShape
}

// Open connects to the database settings names and checks that it
// answers, so a wrong address fails at startup instead of on the first
// request. Its connections show as name in PostgreSQL's pg_stat_activity,
// unless the address or PGAPPNAME names them already. Each connection
// also refuses Go's zero time given for a timestamptz value and returns
// every [time.Time] it reads in UTC. It returns an error from [Validate]
// for an address it refuses, and one that says what to do for a database
// this release may not use as it is: a later release keeps it out, the
// database skipped a release it needed first, it lacks one of this
// release's migrations, no release has finished updating it, or a restore was
// recorded that amplop has not prepared it after. It changes nothing in the
// database.
func Open(ctx context.Context, settings Settings, name string) (*pgxpool.Pool, error) {
	return thisProgram.open(ctx, settings, name, checkUse)
}

// OpenBeforeUpdate is [Open] for a command that works on a database
// [Migrate] may not have updated yet, or one just restored. It refuses only
// a database this release may not update either: a later release keeps it
// out, the database skipped a release it needed first, or a release with
// more migrations began its first install and none finished it. The tables
// may be an older release's, or missing: on this pool a command uses only
// this package's functions made for such a database, e.g. [RecordRestore],
// and PostgreSQL's own commands. Code that reads or writes amplop's rows
// itself uses [Open].
func OpenBeforeUpdate(ctx context.Context, settings Settings, name string) (*pgxpool.Pool, error) {
	return thisProgram.open(ctx, settings, name, checkUpdate)
}

// open is [Open], or [OpenBeforeUpdate], as p runs it: check says which
// database p may go on with.
func (p program) open(ctx context.Context, settings Settings, name string, check databaseCheck) (*pgxpool.Pool, error) {
	cfg, err := poolConfig(settings, name)
	if err != nil {
		return nil, err
	}
	pool, err := connect(ctx, cfg, prepareConn)
	if err != nil {
		return nil, err
	}
	return p.checkPool(ctx, pool, check)
}

// OpenDBOS is [Open], its refusals included, for a pool DBOS runs on, of at
// most size connections, unless the address sets pool_max_conns, which then
// sizes it. Each connection's
// idle_in_transaction_session_timeout is one minute, as on the
// connections DBOS opens itself, unless the server already gives it a
// non-zero value.
func OpenDBOS(ctx context.Context, settings Settings, name string, size int32) (*pgxpool.Pool, error) {
	cfg, err := sizedPoolConfig(settings, name, size)
	if err != nil {
		return nil, err
	}
	pool, err := connect(ctx, cfg, prepareDBOSConn)
	if err != nil {
		return nil, err
	}
	return thisProgram.checkPool(ctx, pool, checkUse)
}

// prepareDBOSConn prepares conn as [prepareConn] does, then gives it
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
	if err := prepareConn(ctx, conn); err != nil {
		return err
	}

	// One round trip: set_config runs only when the current value is 0.
	_, err := conn.Exec(ctx, `SELECT set_config('idle_in_transaction_session_timeout', $1, false)
		WHERE current_setting('idle_in_transaction_session_timeout') = '0'`, idleTxTimeout)
	return err
}

// checkPool returns pool if check lets p go on with its database. For any
// other database it closes pool and returns an error that says what to do. It
// changes nothing in the database.
func (p program) checkPool(ctx context.Context, pool *pgxpool.Pool, check databaseCheck) (*pgxpool.Pool, error) {
	// Closing it leaves the pool open.
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close() //nolint:errcheck // Holds no connection of its own.
	if err := p.checkDatabase(ctx, db, check); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

// connect opens the pool cfg describes, with prepare run on each new
// connection, and checks that the database answers.
func connect(ctx context.Context, cfg *pgxpool.Config, prepare func(context.Context, *pgx.Conn) error) (*pgxpool.Pool, error) {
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

// poolConfig checks settings' address with [Validate], parses it into
// the pool's settings, and sets the password, naming its connections name
// unless the address or PGAPPNAME names them already.
func poolConfig(settings Settings, name string) (*pgxpool.Config, error) {
	// Checked here, not only when the settings are read, so no caller
	// builds a connection from an address that holds a secret.
	if err := Validate(settings.URL); err != nil {
		return nil, err
	}
	cfg, err := pgxpool.ParseConfig(settings.URL)
	if err != nil {
		return nil, err
	}

	// Set on the parsed config, never written into the address, so no
	// library that prints the address prints the password. An empty
	// setting leaves what pgx found in PGPASSWORD or a password file.
	if password := settings.Password.Reveal(); password != "" {
		cfg.ConnConfig.Password = password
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

// sizedPoolConfig is poolConfig with at most size connections, unless the
// address sets pool_max_conns.
func sizedPoolConfig(settings Settings, name string, size int32) (*pgxpool.Config, error) {
	cfg, err := poolConfig(settings, name)
	if err != nil {
		return nil, err
	}

	// pgxpool reads pool_max_conns and drops it, so only pgconn's parse
	// shows whether the address set it: pgconn keeps a URL parameter it
	// does not know as a runtime parameter (pgconn.ParseConfig).
	conn, err := pgconn.ParseConfig(settings.URL)
	if err != nil {
		return nil, err
	}
	if _, set := conn.RuntimeParams[maxConnsParam]; !set {
		cfg.MaxConns = size
	}
	return cfg, nil
}
