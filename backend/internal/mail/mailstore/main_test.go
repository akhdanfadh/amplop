package mailstore

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/sensitive"
)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Options{
		Up: func(ctx context.Context, dbURL string, logger *slog.Logger) error {
			return postgres.Migrate(ctx, databaseSettings(dbURL), logger)
		},
	})
}

// databaseSettings returns the kit's database at dbURL as amplop's
// settings, its password apart from the address.
func databaseSettings(dbURL string) postgres.Settings {
	return postgres.Settings{URL: postgrestest.Address(dbURL), Password: sensitive.NewText(postgrestest.Password())}
}

// refusal is the rule PostgreSQL refused a write for: a constraint, by
// name, or a column's NOT NULL, which has no name.
type refusal struct {
	Constraint string
	// NotNull is the column whose NOT NULL refused the write.
	NotNull string
}

// refusedBy returns the rule PostgreSQL refused err's write for, or the
// zero refusal when err is no refusal of PostgreSQL's.
//
// DESIGN: It reads the error's own fields, which PostgreSQL fills so that
// a program need not read its possibly translated text
// (https://www.postgresql.org/docs/current/errcodes-appendix.html). Most
// names are those PostgreSQL gives a constraint written beside its column,
// e.g. mailboxes_made_by_check, a form its docs do not promise: a renamed
// one fails the test that names it.
func refusedBy(err error) refusal {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	if !ok {
		return refusal{}
	}
	if pgErr.Code == pgerrcode.NotNullViolation {
		return refusal{NotNull: pgErr.ColumnName}
	}
	return refusal{Constraint: pgErr.ConstraintName}
}

// missingUserID is the ID of no user: IDs start at 1.
const missingUserID int64 = -1

// migratedConn returns a connection to a new database with every migration
// applied, closed when the test ends.
func migratedConn(t *testing.T) *pgx.Conn {
	t.Helper()

	conn, err := pgx.Connect(t.Context(), postgrestest.Migrated(t))
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

// setupStorage returns a [DB] on a new migrated database, with no job
// client, and a connection to the same database for checks. Both close
// when the test ends.
func setupStorage(t *testing.T) (*DB, *pgx.Conn) {
	t.Helper()

	conn := migratedConn(t)
	pool, err := postgres.Open(t.Context(), databaseSettings(conn.Config().ConnString()), "amplop test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return New(pool, nil), conn
}
