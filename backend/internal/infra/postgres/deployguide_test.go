package postgres

import (
	"context"
	"net/netip"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/testkit/deployguide"
)

// The operator's guide ends the session that holds the migration lock, which
// it finds by migrationLockID made from Goose's name, and no other: not one of
// the same name, which every connection has when the operator names them.
func TestDeployGuideEndsLockHolder(t *testing.T) {
	// Given a session that holds the migration lock, others of its name whose
	// locks only look like it in pg_locks, and one that waits for the lock, as a
	// backup does.
	url := postgrestest.Empty(t)
	holder := holdMigrationLock(t, url, migrateName, exclusive)
	holdMigrationLock(t, postgrestest.Empty(t), migrateName, exclusive)
	for _, lock := range []string{
		"SELECT pg_advisory_lock($1::bigint + 1)",
		"SELECT pg_advisory_lock($1::bigint + (1::bigint << 32))",
		// The number is above 2^31, so as an integer it is negative.
		"SELECT pg_advisory_lock(0, ($1::bigint - (1::bigint << 32))::integer)",
	} {
		_, err := connectAs(t, url, migrateName).Exec(t.Context(), lock, migrationLockID)
		require.NoError(t, err)
	}
	backup := connectAs(t, url, migrateName)
	waited := postgrestest.Blocked(t, holder, func() error {
		_, err := backup.Exec(t.Context(), "SELECT "+shared+"($1)", migrationLockID)
		return err
	})
	operator := connectAs(t, url, "psql")

	// When
	rows, err := operator.Query(t.Context(), deployguide.Statement(t, "pg_terminate_backend(pid) FROM pg_locks WHERE"))
	require.NoError(t, err)
	ended, err := pgx.CollectRows(rows, pgx.RowTo[bool])

	// Then it ended one session, the holder's, and the waiting one has the lock.
	require.NoError(t, err)
	require.Equal(t, []bool{true}, ended)
	var end *pgconn.PgError
	_, err = holder.WaitForNotification(t.Context())
	require.ErrorAs(t, err, &end)
	assert.Equal(t, "57P01", end.Code, "admin_shutdown (https://www.postgresql.org/docs/18/errcodes-appendix.html)")
	assert.NoError(t, postgrestest.Receive(t, waited))
}

// The operator's guide lists the session an update of its database waits for,
// once, and not the update, which itself keeps members' requests waiting: an
// operator ends what the list names. The name and the state say what it is.
func TestDeployGuideListsBlocker(t *testing.T) {
	// Given a dump that keeps an update waiting, in two databases.
	url := postgrestest.Empty(t)
	dump := dumpBeforeUpdate(t, url)
	dumpBeforeUpdate(t, postgrestest.Empty(t))
	operator := connectAs(t, url, "psql")

	// When
	rows, err := operator.Query(t.Context(), deployguide.Statement(t, "pg_blocking_pids"))
	require.NoError(t, err)
	type blocker struct {
		pid         uint32
		name, state string
	}
	listed, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (blocker, error) {
		var b blocker
		err := row.Scan(&b.pid, &b.name, &b.state, nil, nil)
		return b, err
	})

	// Then
	require.NoError(t, err)
	assert.Equal(t, []blocker{{dump.PgConn().PID(), "pg_dump", "idle in transaction"}}, listed)
}

// dumpBeforeUpdate returns a session that has read a table in the database at
// url, as pg_dump does, and still has its transaction open. Two sessions wait
// for it, an update that changes the table and one that empties it, and a
// request that reads the table waits behind them. All end with the test.
func dumpBeforeUpdate(t *testing.T, url string) *pgx.Conn {
	t.Helper()
	dump := connectAs(t, url, "pg_dump")
	for _, sql := range []string{"CREATE TABLE mail (id bigint)", "BEGIN", "SELECT id FROM mail"} {
		_, err := dump.Exec(t.Context(), sql)
		require.NoError(t, err)
	}
	for _, sql := range []string{"ALTER TABLE mail ADD COLUMN size bigint", "TRUNCATE mail", "SELECT id FROM mail"} {
		waiter := connectAs(t, url, migrateName)
		waited := postgrestest.Blocked(t, dump, func() error {
			_, err := waiter.Exec(t.Context(), sql)
			return err
		})
		// The test's context ends the wait.
		t.Cleanup(func() { assert.ErrorIs(t, <-waited, context.Canceled) })
	}
	return dump
}

// The operator's guide lists each copy that still runs on a restored database,
// once, by the name and address of its connection, and no other session.
func TestDeployGuideListsCopies(t *testing.T) {
	// Given two copies, one under the operator's own name, a worker's name, a
	// backup that keeps updates waiting, a copy of another database, and one
	// that stopped.
	url := postgrestest.Migrated(t)
	holdCopyLock(t, url, "amplop api")
	holdCopyLock(t, url+"&application_name=mail", "amplop worker worker")
	holdMigrationLock(t, url, "amplop backup", shared)
	name, err := HoldLock(t.Context(), databaseSettings(url), "amplop name-lock worker", "amplop.worker-name:worker")
	require.NoError(t, err)
	defer name.Release()
	holdCopyLock(t, postgrestest.Migrated(t), "amplop all worker")
	holdCopyLock(t, url, "amplop all stopped").Release()
	operator := connectAs(t, url, "psql")

	// When
	rows, err := operator.Query(t.Context(), deployguide.Statement(t, "amplop.copy"))
	require.NoError(t, err)
	listed, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (string, error) {
		var name string
		var address netip.Addr
		err := row.Scan(&name, &address)
		assert.True(t, address.IsValid())
		return name, err
	})

	// Then
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"amplop api", "mail"}, listed)
}
