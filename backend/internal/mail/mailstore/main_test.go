package mailstore

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailjobs"
	"amplop/internal/util/sensitive"
)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Options{
		Up: func(ctx context.Context, dbURL string, logger *slog.Logger) error {
			return postgres.Migrate(ctx, databaseSettings(dbURL), nil, logger)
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

// setupStorage returns a [DB] on a new migrated database that saves jobs
// through the real job client, as the program does, and a connection to
// the same database for checks. Both close when the test ends.
func setupStorage(t *testing.T) (*DB, *pgx.Conn) {
	t.Helper()

	conn := migratedConn(t)
	settings := databaseSettings(conn.Config().ConnString())
	pool, err := postgres.Open(t.Context(), settings, "amplop test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	kit, err := dbosutil.NewClient(t.Context(), settings, "amplop test", slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, kit.Close()) })
	return New(pool, mailjobs.NewClient(kit)), conn
}

// savedJobs returns how many runs of workflow DBOS holds. DBOS keeps one
// row per run in this table.
func savedJobs(t *testing.T, conn *pgx.Conn, workflow string) int {
	t.Helper()
	var count int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM dbos.workflow_status WHERE name = $1", workflow).Scan(&count))
	return count
}

// refuseJob makes DBOS refuse to save every run of workflow, one of the
// tests' own names, from now on, with an error that reads "job refused".
func refuseJob(t *testing.T, conn *pgx.Conn, workflow string) {
	t.Helper()
	_, err := conn.Exec(t.Context(), `CREATE OR REPLACE FUNCTION refuse_job() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'job refused'; END $$`)
	require.NoError(t, err)
	// A trigger's WHEN takes no parameter, so the name goes into the text.
	_, err = conn.Exec(t.Context(), `CREATE TRIGGER "refuse `+workflow+`" BEFORE INSERT ON dbos.workflow_status
		FOR EACH ROW WHEN (NEW.name = '`+workflow+`') EXECUTE FUNCTION refuse_job()`)
	require.NoError(t, err)
}

// keepCredential has a disconnect keep any account's token for the job that
// revokes it, as [connectedaccount.Service.Disconnect] does for one a key
// opens.
func keepCredential(connectedaccount.StoredAccount) bool { return true }
