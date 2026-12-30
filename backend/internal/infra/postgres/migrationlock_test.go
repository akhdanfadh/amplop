package postgres

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
)

// A test of a wait runs in a testing/synctest bubble against the real
// PostgreSQL. A goroutine that reads from the network does not count as
// waiting, so the bubble's time stands still while a query runs and jumps over
// each wait between two.
//
// DESIGN: synctest's own advice is "Avoid using the network. Use a fake
// network implementation as needed." (https://pkg.go.dev/testing/synctest).
// These tests depart from it so that one test holds the real lock, the wait,
// and its length together. A PostgreSQL that stalls ends one only at go
// test's own timeout.

// waitingLine is the message of a waiting update.
const waitingLine = "waiting for the migration lock"

// PostgreSQL's functions that take the migration lock, as an update does and
// as a backup does.
const (
	exclusive = "pg_advisory_lock"
	shared    = "pg_advisory_lock_shared"
)

// updateSession returns the one session an update of the database at url runs
// on, closed when the test ends. Each change is made to its settings first.
func updateSession(t *testing.T, url string, changes ...func(*pgxpool.Config)) *pgxpool.Pool {
	t.Helper()
	cfg, err := poolConfig(databaseSettings(url), migrateName)
	require.NoError(t, err)
	for _, change := range changes {
		change(cfg)
	}
	pool, err := openUpdateSession(t.Context(), cfg, postgresMajor)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return pool
}

// network connects to PostgreSQL as pgx does, until silent is set: from then on
// no answer arrives, on any connection.
type network struct{ silent atomic.Bool }

// dial connects to address. Called in a bubble, it returns a connection whose
// silent reads let the bubble's time pass.
func (n *network) dial(ctx context.Context, name, address string) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, name, address)
	if err != nil {
		return nil, err
	}
	// Nobody writes to the pipe's other end, so a read of it waits until its
	// deadline or its close.
	silence, _ := net.Pipe()
	return silentConn{conn, silence, &n.silent}, nil
}

// silentConn is a connection that reads from silence instead once silent is
// set.
type silentConn struct {
	net.Conn
	silence net.Conn
	silent  *atomic.Bool
}

func (c silentConn) Read(p []byte) (int, error) {
	if c.silent.Load() {
		return c.silence.Read(p)
	}
	return c.Conn.Read(p)
}

func (c silentConn) SetDeadline(at time.Time) error {
	return errors.Join(c.Conn.SetDeadline(at), c.silence.SetDeadline(at))
}

func (c silentConn) Close() error {
	return errors.Join(c.Conn.Close(), c.silence.Close())
}

// holdMigrationLock takes the migration lock of the database at url with
// function, [exclusive] or [shared], on a session named name. The session
// holds it until [letGo] or the test's end.
func holdMigrationLock(t *testing.T, url, name, function string) *pgx.Conn {
	t.Helper()
	conn := connectAs(t, url, name)
	_, err := conn.Exec(t.Context(), "SELECT "+function+"($1)", migrationLockID)
	require.NoError(t, err)
	return conn
}

// letGo lets go of the migration lock holder has.
func letGo(t *testing.T, holder *pgx.Conn) {
	t.Helper()
	_, err := holder.Exec(t.Context(), "SELECT pg_advisory_unlock_all()")
	require.NoError(t, err)
}

// endUpdateSessions ends every session named as an update's on conn's
// database, and returns once they are gone.
func endUpdateSessions(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	var ended bool
	require.NoError(t, conn.QueryRow(t.Context(), `SELECT bool_and(pg_terminate_backend(pid, 60000)) FROM pg_stat_activity
		WHERE datname = current_database() AND application_name = $1`, migrateName).Scan(&ended))
	require.True(t, ended)
}

// migrateWithoutWait migrates the database at url as p does, logging to
// handler, and returns its error: context.Canceled if it waits for the
// migration lock.
func migrateWithoutWait(t *testing.T, p program, url string, handler slog.Handler) error {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stop := lineHandler{slog.DiscardHandler, waitingLine, cancel}
	return p.migrate(ctx, databaseSettings(url), nil, slog.New(slog.NewMultiHandler(handler, stop)))
}

// A program with something to update waits for the migration lock for as long
// as another session holds it. It says so at once and every 30 seconds, with
// who holds the lock: an update holds it alone, a backup shares it, whatever
// name the operator gave their sessions. It goes on within a second of the
// lock being free. lockLogInterval and lockRetryInterval are the two times.
func TestMigrateWaits(t *testing.T) {
	for name, c := range map[string]struct{ function, session, heldBy string }{
		"an update's lock is waited for": {exclusive, "amplop migrate", "an update"},
		"a backup's lock is waited for":  {shared, "mail", "a backup"},
	} {
		t.Run(name, func(t *testing.T) {
			// Given a database with something to update, and a session that holds
			// the lock for longer than 5 minutes.
			url := postgrestest.MigratedTo(t, newestOf(t, thisProgram)-1)
			synctest.Test(t, func(t *testing.T) {
				holder := holdMigrationLock(t, url, c.session, c.function)
				free := make(chan time.Time, 1)
				release := time.AfterFunc(5*time.Minute+45*time.Second+500*time.Millisecond, func() {
					at := microtime.Now()
					letGo(t, holder)
					free <- at
				})
				defer release.Stop()
				var logs bytes.Buffer
				start := microtime.Now()
				var said []time.Duration
				waiting := lineHandler{slog.DiscardHandler, waitingLine, func() { said = append(said, microtime.Now().Sub(start)) }}

				// When
				err := Migrate(t.Context(), databaseSettings(url), nil, slog.New(slog.NewMultiHandler(slog.NewTextHandler(&logs, nil), waiting)))

				// Then
				require.NoError(t, err)
				assert.LessOrEqual(t, microtime.Now().Sub(<-free), time.Second)
				require.Len(t, said, 12)
				for i, at := range said {
					want := time.Duration(i) * 30 * time.Second
					assert.Equal(t, want, at)
					assert.Contains(t, logs.String(), `level=INFO msg="`+waitingLine+`" held_by="`+c.heldBy+`" session=`+quoted(c.session)+` waited=`+want.String()+"\n")
				}
			})
			assert.Equal(t, newestOf(t, thisProgram), savedState(t, url).applied)
		})
	}
}

// quoted returns text as [slog.TextHandler] writes it.
func quoted(text string) string {
	if strings.Contains(text, " ") {
		return `"` + text + `"`
	}
	return text
}

// The line of a wait names the session that holds the migration lock, and no
// other whose lock only looks like it in pg_locks. It comes at once, which is
// checked here on the real clock: two readings of the fake one never differ by
// the microsecond that can put a line off.
func TestMigrateWaitNamesHolder(t *testing.T) {
	for name, c := range map[string]struct {
		// lock takes or asks for the other session's lock, given the migration
		// lock's number.
		lock          string
		otherDatabase bool
		waits         bool // lock waits for the holder
	}{
		"not one that holds the same number in another database": {lock: "SELECT pg_advisory_lock($1)", otherDatabase: true},
		"not one that waits for the lock too":                    {lock: "SELECT pg_advisory_lock($1)", waits: true},
		// The number is above 2^31, so as an integer it is negative.
		"not one that holds a lock of two numbers":             {lock: "SELECT pg_advisory_lock(0, ($1::bigint - (1::bigint << 32))::integer)"},
		"not one that holds a number with the same lower half": {lock: "SELECT pg_advisory_lock($1::bigint + (1::bigint << 32))"},
	} {
		t.Run(name, func(t *testing.T) {
			// Given a database with something to update, a backup that holds the
			// lock, and the other session.
			url := postgrestest.MigratedTo(t, newestOf(t, thisProgram)-1)
			holder := holdMigrationLock(t, url, "holder", shared)
			otherURL := url
			if c.otherDatabase {
				otherURL = postgrestest.Empty(t)
			}
			other := connectAs(t, otherURL, "other")
			lock := func() error {
				_, err := other.Exec(t.Context(), c.lock, migrationLockID)
				return err
			}
			if c.waits {
				asked := postgrestest.Blocked(t, holder, lock)
				// The test's context ends the wait.
				t.Cleanup(func() { assert.ErrorIs(t, <-asked, context.Canceled) })
			} else {
				require.NoError(t, lock())
			}
			var logs bytes.Buffer

			// When
			err := migrateWithoutWait(t, thisProgram, url, slog.NewTextHandler(&logs, nil))

			// Then
			require.ErrorIs(t, err, context.Canceled)
			assert.Contains(t, logs.String(), `msg="`+waitingLine+`" held_by="a backup" session=holder waited=0s`+"\n")
		})
	}
}

// When several sessions share the migration lock, e.g. two backups, the line
// names each once, so an operator knows every session to look for.
func TestMigrateWaitNamesHolders(t *testing.T) {
	// Given
	url := postgrestest.MigratedTo(t, newestOf(t, thisProgram)-1)
	for _, name := range []string{"nightly", "weekly", "weekly"} {
		holdMigrationLock(t, url, name, shared)
	}
	var logs bytes.Buffer

	// When
	err := migrateWithoutWait(t, thisProgram, url, slog.NewTextHandler(&logs, nil))

	// Then
	require.ErrorIs(t, err, context.Canceled)
	assert.Contains(t, logs.String(), `msg="`+waitingLine+`" held_by="a backup" session="nightly, weekly"`)
}

// A wait that was held up for minutes, e.g. by a database that answered late,
// logs one line afterwards, and then goes on at each full lockLogInterval.
func TestMigrateWaitHeldUp(t *testing.T) {
	// Given a wait that stands still for 5 minutes and 10 seconds at its first
	// line. The test's time does not move while PostgreSQL works, so the logger
	// stands in for a slow answer.
	url := postgrestest.MigratedTo(t, newestOf(t, thisProgram)-1)
	synctest.Test(t, func(t *testing.T) {
		holder := holdMigrationLock(t, url, "amplop backup", shared)
		release := time.AfterFunc(5*time.Minute+45*time.Second, func() { letGo(t, holder) })
		defer release.Stop()
		start := microtime.Now()
		var said []time.Duration
		logger := slog.New(lineHandler{slog.DiscardHandler, waitingLine, func() {
			said = append(said, microtime.Now().Sub(start))
			if len(said) == 1 {
				time.Sleep(5*time.Minute + 10*time.Second)
			}
		}})

		// When
		err := Migrate(t.Context(), databaseSettings(url), nil, logger)

		// Then
		require.NoError(t, err)
		assert.Equal(t, []time.Duration{0, 5*time.Minute + 10*time.Second, 5*time.Minute + 30*time.Second}, said)
	})
}

// Each kind of work alone makes a program wait for the migration lock, and is
// then done.
func TestMigrateWaitsForWork(t *testing.T) {
	newest := newestOf(t, thisProgram)
	next := laterProgram(t, release{"v0.1.0", newest}, addFirst)
	raise := thisProgram
	raise.previous = release{"v0.1.0", newest}
	for name, c := range map[string]struct {
		p program
		// change is made to a database this program updated.
		change string
	}{
		"a migration file is work":                        {next, "SELECT 1"},
		"a later oldest release is work":                  {raise, "SELECT 1"},
		"a first install that never finished is work":     {thisProgram, "DELETE FROM oldest_program"},
		"workflow tables of an older version are work":    {thisProgram, "UPDATE dbos.dbos_migrations SET version = version - 1"},
		"workflow tables that are not there yet are work": {thisProgram, "DROP SCHEMA dbos CASCADE"},
		"a recorded restore is work":                      {thisProgram, "INSERT INTO recorded_restore (recorded_at) VALUES (now())"},
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			url := postgrestest.Migrated(t)
			conn, err := pgx.Connect(t.Context(), url)
			require.NoError(t, err)
			defer conn.Close(context.Background())
			workflowTables := workflowTablesVersion(t, conn)
			_, err = conn.Exec(t.Context(), c.change)
			require.NoError(t, err)
			waited := false
			synctest.Test(t, func(t *testing.T) {
				holder := holdMigrationLock(t, url, "amplop backup", shared)
				logger := slog.New(lineHandler{slog.DiscardHandler, waitingLine, func() {
					waited = true
					letGo(t, holder)
				}})

				// When
				err := c.p.migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, logger)

				// Then
				require.NoError(t, err)
			})
			assert.True(t, waited, "it did not wait")
			state := savedState(t, url)
			assert.Equal(t, newestOf(t, c.p), state.applied)
			assert.Equal(t, &c.p.previous, state.oldest)
			assert.False(t, state.restoreRecorded)
			assert.Equal(t, workflowTables, workflowTablesVersion(t, conn))
		})
	}
}

// A copy that waited while another one prepared the restored database finds
// that done: it neither fails nor prepares the database a second time.
func TestMigrateRestoredDuringWait(t *testing.T) {
	// Given a restored database, and another copy that holds the lock, prepares
	// the database while this one waits, and lets go.
	url, pool := restoredDatabase(t)
	var generation uuid.UUID
	synctest.Test(t, func(t *testing.T) {
		holder := holdMigrationLock(t, url, "amplop migrate", exclusive)
		logger := slog.New(lineHandler{slog.DiscardHandler, waitingLine, func() {
			session := updateSession(t, url)
			require.NoError(t, updateOn(t, thisProgram, session, discard))
			var err error
			generation, err = Generation(t.Context(), session)
			require.NoError(t, err)
			letGo(t, holder)
		}})

		// When
		err := Migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, logger)

		// Then
		require.NoError(t, err)
	})
	after := readRestoreState(t, pool)
	assert.Equal(t, generation, after.Generation)
	assert.Equal(t, []time.Time{recordedAt}, after.Events)
	assert.Empty(t, after.Records)
}

// A program with nothing to update does not wait for the migration lock, and
// logs the same lines of amplop's own whether another session holds it or not:
// also one the next release's database is new to. While another session holds
// it, the program only looks, and DBOS's lines of that look are left out: they
// would read as if it updated the workflow tables.
func TestMigrateNothingToUpdate(t *testing.T) {
	next := laterProgram(t, release{"v0.1.0", newestOf(t, thisProgram)}, addFirst)
	const newer = "the database has migrations of a later release, and this release may run on it: nothing to apply"
	for name, c := range map[string]struct {
		updated program // the program that updated the database
		line    string
	}{
		"on its own database it is up to date":                   {thisProgram, "database up to date"},
		"on the next release's database it has nothing to apply": {next, newer},
	} {
		for lock, function := range map[string]string{"the lock free": "", "an update's lock held": exclusive, "a backup's lock held": shared} {
			t.Run(name+", "+lock, func(t *testing.T) {
				// Given
				url := postgrestest.Migrated(t)
				require.NoError(t, c.updated.migrate(t.Context(), databaseSettings(url), nil, discard))
				before := savedState(t, url)
				if function != "" {
					holdMigrationLock(t, url, "another", function)
				}
				var logs bytes.Buffer

				// When
				err := migrateWithoutWait(t, thisProgram, url, slog.NewTextHandler(&logs, nil))

				// Then
				require.NoError(t, err)
				assert.Equal(t, before, savedState(t, url))
				for _, line := range []string{"database up to date", newer} {
					assert.Equal(t, line == c.line, strings.Contains(logs.String(), `level=INFO msg="`+line+`"`), line)
				}
				assert.Contains(t, logs.String(), `level=INFO msg="workflow tables up to date"`)
				if function != "" {
					assert.Equal(t, 2, strings.Count(logs.String(), "\n"), "it logs more than amplop's two lines:\n%s", logs.String())
				}
			})
		}
	}
}

// While the next release's update runs, a copy of the release before it that
// starts again goes on at once, and may use the database.
func TestMigrateDuringNextUpdate(t *testing.T) {
	for name, c := range map[string]struct {
		// after is the line the update logs just before the copy starts.
		after string
		// newerTables is by how much the next release's workflow tables are newer
		// than this one's.
		newerTables int
	}{
		"once the update has applied its file":              {"applied migration", 0},
		"once the update has brought newer workflow tables": {"workflow tables up to date", 1},
	} {
		t.Run(name, func(t *testing.T) {
			// Given the next release's update, stopped at its line. The test raises
			// the tables' version itself: only another SDK would.
			url := postgrestest.Migrated(t)
			_, err := connectAs(t, url, "test").Exec(t.Context(), "UPDATE dbos.dbos_migrations SET version = version + $1", c.newerTables)
			require.NoError(t, err)
			next := laterProgram(t, release{"v0.1.0", newestOf(t, thisProgram)}, addFirst)
			started := false
			logger := slog.New(lineHandler{slog.DiscardHandler, c.after, func() {
				// When the release before starts.
				err := migrateWithoutWait(t, thisProgram, url, slog.DiscardHandler)

				// Then
				require.NoError(t, err)
				require.NoError(t, openAs(t, thisProgram, url))
				started = true
			}})
			require.NoError(t, next.migrate(t.Context(), databaseSettings(url), nil, logger))
			assert.True(t, started)
		})
	}
}

// A release the database's row keeps out is refused at once, also while
// another session holds the migration lock: no update can let it in.
func TestMigrateKeptOutWithoutWait(t *testing.T) {
	// Given a database that two releases after this one updated.
	url := postgrestest.Migrated(t)
	last := laterProgram(t, release{"v0.2.0", newestOf(t, thisProgram) + 1}, addFirst, addSecond)
	require.NoError(t, last.migrate(t.Context(), databaseSettings(url), nil, discard))
	holdMigrationLock(t, url, "amplop backup", shared)

	// When
	err := migrateWithoutWait(t, thisProgram, url, slog.DiscardHandler)

	// Then
	require.ErrorContains(t, err, "needs amplop v0.2.0 or a later release")
}

// A database whose state cannot be read is refused at once with the reason,
// also while another session holds the migration lock.
func TestMigrateUnreadableWithoutWait(t *testing.T) {
	// Given
	url := postgrestest.Migrated(t)
	_, err := connectAs(t, url, "test").Exec(t.Context(), "ALTER TABLE oldest_program DROP COLUMN release")
	require.NoError(t, err)
	holdMigrationLock(t, url, "amplop backup", shared)

	// When
	err = migrateWithoutWait(t, thisProgram, url, slog.DiscardHandler)

	// Then
	require.ErrorContains(t, err, `column "release" does not exist`)
}

// A program that loses its session while it looks whether it has something to
// update stops with PostgreSQL's reason.
func TestMigrateLostDuringLook(t *testing.T) {
	// Given a database that ends the session which reads the workflow tables'
	// version, and another session's lock, without which nothing looks.
	url := postgrestest.Migrated(t)
	_, err := connectAs(t, url, "test").Exec(t.Context(), `ALTER TABLE dbos.dbos_migrations RENAME TO real_migrations;
		CREATE FUNCTION end_session() RETURNS boolean LANGUAGE plpgsql AS $$ BEGIN
			PERFORM pg_terminate_backend(pg_backend_pid());
			RETURN true;
		END $$;
		CREATE VIEW dbos.dbos_migrations AS SELECT * FROM dbos.real_migrations WHERE end_session()`)
	require.NoError(t, err)
	holdMigrationLock(t, url, "amplop backup", shared)

	// When
	err = migrateWithoutWait(t, thisProgram, url, slog.DiscardHandler)

	// Then
	require.ErrorContains(t, err, "check the workflow tables: ")
	require.ErrorContains(t, err, "terminating connection")
}

// Only a lost session makes a failed wait name what the look before it said:
// any other error, e.g. a stop's, has its own reason.
func TestWaitError(t *testing.T) {
	look := errors.New("the tables are of an older version")
	silent := "PostgreSQL did not answer for " + lockAnswerTimeout.String() + " while the update waited for the migration lock, so the update stopped"
	for name, c := range map[string]struct {
		err, lookErr error
		want         string
	}{
		"a session lost after a failed look names both": {errUpdateSessionLost, look, errUpdateSessionLost.Error() + ": check the workflow tables: " + look.Error()},
		"a session lost after no failed look is named":  {errUpdateSessionLost, nil, errUpdateSessionLost.Error()},
		"a stop after a failed look stays a stop":       {context.Canceled, look, context.Canceled.Error()},
		"no answer after a failed look is named alone":  {errNoAnswer, look, silent},
	} {
		t.Run(name, func(t *testing.T) {
			// When
			err := waitError(c.err, c.lookErr)

			// Then
			require.EqualError(t, err, c.want)
			require.ErrorIs(t, err, c.err)
		})
	}
}

// A program asked to stop while it waits for the migration lock ends at once,
// with its context's error.
func TestMigrateStoppedDuringWait(t *testing.T) {
	// Given a database with something to update, and another session's lock.
	url := postgrestest.MigratedTo(t, newestOf(t, thisProgram)-1)
	synctest.Test(t, func(t *testing.T) {
		holdMigrationLock(t, url, "amplop backup", shared)
		start := microtime.Now()

		// When the stop comes with the first line of the wait.
		err := migrateWithoutWait(t, thisProgram, url, slog.DiscardHandler)

		// Then
		require.ErrorIs(t, err, context.Canceled)
		assert.Zero(t, microtime.Now().Sub(start))
	})
}

// A waiting program whose session PostgreSQL ends stops with PostgreSQL's
// reason.
func TestMigrateLostDuringWait(t *testing.T) {
	// Given a program that waits, and whose session ends at its first line.
	url := postgrestest.MigratedTo(t, newestOf(t, thisProgram)-1)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	synctest.Test(t, func(t *testing.T) {
		holder := holdMigrationLock(t, url, "amplop backup", shared)
		logger := slog.New(lineHandler{slog.DiscardHandler, waitingLine, func() {
			endUpdateSessions(t, holder)
			// Longer than a connection may be idle before pgxpool would ping
			// it, which is a second.
			time.Sleep(2 * time.Second)
		}})

		// When
		err := Migrate(t.Context(), databaseSettings(url), nil, logger)

		// Then
		require.ErrorContains(t, err, "terminating connection")
	})
}

// A waiting program whose PostgreSQL leaves a question unanswered for
// lockAnswerTimeout stops with an error that says so. A stop that comes first
// ends it at once, with its context's error.
func TestWaitSilentDatabase(t *testing.T) {
	// Later than any limit: it ends a question that has none.
	const late = 5 * time.Minute
	for name, c := range map[string]struct {
		// afterLine is whether the first line is still answered, and the try
		// after it is not.
		afterLine bool
		stopAt    time.Duration
		want      error
		wantAt    time.Duration
	}{
		"silent at the line's query, it stops": {false, late, errNoAnswer, lockAnswerTimeout},
		"silent at a try, it stops":            {true, late, errNoAnswer, lockRetryInterval + lockAnswerTimeout},
		"a stop during the silence is a stop":  {false, lockAnswerTimeout / 2, context.Canceled, lockAnswerTimeout / 2},
	} {
		t.Run(name, func(t *testing.T) {
			// Given a lock that is held, and a network that goes silent.
			url := postgrestest.Migrated(t)
			synctest.Test(t, func(t *testing.T) {
				holdMigrationLock(t, url, "amplop backup", shared)
				var n network
				db := stdlib.OpenDBFromPool(updateSession(t, url, func(cfg *pgxpool.Config) { cfg.ConnConfig.DialFunc = n.dial }))
				defer db.Close()
				n.silent.Store(!c.afterLine)
				logger := slog.New(lineHandler{slog.DiscardHandler, waitingLine, func() { n.silent.Store(true) }})
				ctx, stop := context.WithCancel(t.Context())
				defer stop()
				defer time.AfterFunc(c.stopAt, stop).Stop()
				start := microtime.Now()

				// When
				err := waitForMigrationLock(ctx, db, logger)

				// Then
				require.ErrorIs(t, err, c.want)
				assert.Equal(t, c.wantAt, microtime.Now().Sub(start))
			})
		})
	}
}

// A wait that finds the lock's holder gone names nobody, and gets the lock at
// its next try.
func TestWaitWithoutHolder(t *testing.T) {
	// Given
	url := postgrestest.Migrated(t)
	synctest.Test(t, func(t *testing.T) {
		db := stdlib.OpenDBFromPool(updateSession(t, url))
		defer db.Close()
		said := false

		// When
		err := waitForMigrationLock(t.Context(), db, slog.New(lineHandler{slog.DiscardHandler, waitingLine, func() { said = true }}))

		// Then
		require.NoError(t, err)
		assert.False(t, said)
	})
}

// A wait that finds the lock's holder gone, and another session holding the
// lock at its next try, says so then, not first after lockLogInterval.
func TestWaitSecondHolder(t *testing.T) {
	// Given a lock that is free when the wait begins, and that a backup takes
	// half a second later, for longer than lockLogInterval.
	url := postgrestest.Migrated(t)
	synctest.Test(t, func(t *testing.T) {
		db := stdlib.OpenDBFromPool(updateSession(t, url))
		defer db.Close()
		backup := connectAs(t, url, "amplop backup")
		done := make(chan struct{})
		go func() {
			defer close(done)
			time.Sleep(500 * time.Millisecond)
			_, err := backup.Exec(t.Context(), "SELECT "+shared+"($1)", migrationLockID)
			assert.NoError(t, err)
			time.Sleep(45 * time.Second)
			_, err = backup.Exec(t.Context(), "SELECT pg_advisory_unlock_all()")
			assert.NoError(t, err)
		}()
		defer func() { <-done }()
		start := microtime.Now()
		var said []time.Duration

		// When
		err := waitForMigrationLock(t.Context(), db, slog.New(lineHandler{slog.DiscardHandler, waitingLine, func() { said = append(said, microtime.Now().Sub(start)) }}))

		// Then
		require.NoError(t, err)
		assert.Equal(t, []time.Duration{time.Second, 30 * time.Second}, said)
	})
}

// An update keeps its session through a wait that is longer than pgxpool
// keeps a connection, whatever the address says of a pool's connections.
func TestMigrateLongWait(t *testing.T) {
	for name, parameters := range map[string]string{
		"with pgxpool's own limits": "",
		// The pool looks for idle and old connections between two tries.
		"with an address's own limits": "&pool_health_check_period=1500ms&pool_max_conn_lifetime=1m&pool_max_conn_idle_time=1ms&pool_ping_timeout=1ns" +
			"&pool_max_conns=4&pool_min_conns=4&pool_min_idle_conns=4",
	} {
		t.Run(name, func(t *testing.T) {
			// Given a lock held for longer than pgxpool's default limit on a
			// connection's age, an hour.
			url := postgrestest.MigratedTo(t, newestOf(t, thisProgram)-1)
			synctest.Test(t, func(t *testing.T) {
				holder := holdMigrationLock(t, url, "amplop backup", shared)
				release := time.AfterFunc(70*time.Minute, func() { letGo(t, holder) })
				defer release.Stop()

				// When
				err := Migrate(t.Context(), databaseSettings(url+parameters), nil, discard)

				// Then
				require.NoError(t, err)
			})
		})
	}
}

// An update opens its session where the caller sees why it fails, and no other
// in the background, whatever minimum the address asks for.
func TestUpdateSessionNoMinimum(t *testing.T) {
	// Given
	url := postgrestest.Migrated(t) + "&pool_min_conns=4&pool_min_idle_conns=4"

	// When
	cfg := updateSession(t, url).Config()

	// Then
	assert.Zero(t, cfg.MinConns)
	assert.Zero(t, cfg.MinIdleConns)
}

// Once an update's session has ended, the next use says why, and every later
// one fails: a new session would not hold the migration lock.
func TestUpdateSessionLost(t *testing.T) {
	// Given a session that ended, and a first use that said so.
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	pool := updateSession(t, url)
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close()
	endUpdateSessions(t, conn)
	require.ErrorContains(t, waitForMigrationLock(t.Context(), db, discard), "terminating connection")

	// When
	_, err = pool.Exec(t.Context(), "SELECT 1")

	// Then
	require.ErrorIs(t, err, errUpdateSessionLost)
}

// While something uses the update's session, a second use waits for it: it
// neither opens another session nor fails.
func TestUpdateSessionSecondUse(t *testing.T) {
	// Given
	url := postgrestest.Migrated(t)
	synctest.Test(t, func(t *testing.T) {
		pool := updateSession(t, url)
		conn, err := pool.Acquire(t.Context())
		require.NoError(t, err)
		defer conn.Release()

		// When
		asked := make(chan error, 1)
		go func() {
			_, err := pool.Exec(t.Context(), "SELECT 1")
			asked <- err
		}()
		synctest.Wait()

		// Then
		assert.Empty(t, asked, "the second use did not wait")
		conn.Release()
		require.NoError(t, <-asked)
	})
}

// An update runs on one session, which PostgreSQL ends about half a minute
// after the machine at its other end vanished, a running statement included.
// queries/heldlocks.sql and queries/migrationlock.sql say what the values do,
// and idleTxTimeout is the last one.
func TestUpdateSessionSettings(t *testing.T) {
	// Given an empty database that notes the settings of the session behind
	// each table, index, or other thing that is made.
	url := postgrestest.Empty(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	_, err = conn.Exec(t.Context(), `CREATE SCHEMA seen;
		CREATE TABLE seen.sessions (pid int, workflow_tables bool, settings text);
		CREATE FUNCTION seen.note() RETURNS event_trigger LANGUAGE plpgsql AS $$ BEGIN
			INSERT INTO seen.sessions SELECT pg_backend_pid(), bool_or(coalesce(schema_name = 'dbos' OR object_identity = 'dbos', false)),
				`+sessionSettings+` FROM pg_event_trigger_ddl_commands();
		END $$;
		CREATE EVENT TRIGGER note ON ddl_command_end EXECUTE FUNCTION seen.note()`)
	require.NoError(t, err)

	// When
	err = Migrate(t.Context(), databaseSettings(url), nil, discard)

	// Then amplop's files and the workflow tables were made on one session.
	require.NoError(t, err)
	var sessions, parts int
	var settings []string
	require.NoError(t, conn.QueryRow(t.Context(), `SELECT count(DISTINCT pid), count(DISTINCT workflow_tables), array_agg(DISTINCT settings) FROM seen.sessions`).
		Scan(&sessions, &parts, &settings))
	assert.Equal(t, 1, sessions)
	assert.Equal(t, 2, parts, "it saw only one of the two steps")
	assert.Equal(t, []string{"20 5 3 35000 5s 1min"}, settings)
}

// An update whose session ends, and with it the migration lock, changes
// nothing more: a second one that then updates the database is not disturbed.
func TestMigrateLostSession(t *testing.T) {
	for name, c := range map[string]struct {
		p program
		// change is made to a database this program updated, so that p's
		// update writes a version to table.
		change, table string
	}{
		"during one of amplop's files": {
			p:      laterProgram(t, release{"v0.1.0", newestOf(t, thisProgram)}, addFirst),
			change: "SELECT 1", table: "goose_db_version",
		},
		"during the workflow tables' migration": {
			p:      thisProgram,
			change: "UPDATE dbos.dbos_migrations SET version = version - 2", table: "dbos.dbos_migrations",
		},
	} {
		t.Run(name, func(t *testing.T) {
			// Given an update that waits, as it saves a version, for a table the
			// test holds, and a note of each version it saved.
			url := postgrestest.Migrated(t)
			conn, err := pgx.Connect(t.Context(), url)
			require.NoError(t, err)
			defer conn.Close(context.Background())
			workflowTables := workflowTablesVersion(t, conn)
			_, err = conn.Exec(t.Context(), c.change)
			require.NoError(t, err)
			_, err = conn.Exec(t.Context(), `CREATE TABLE gate (); CREATE TABLE saved (session text);
				CREATE FUNCTION wait_at_gate() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
					IF current_setting('application_name') = 'first' THEN LOCK TABLE gate; END IF;
					RETURN NULL;
				END $$;
				CREATE FUNCTION note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
					INSERT INTO saved VALUES (current_setting('application_name'));
					RETURN NULL;
				END $$;
				CREATE TRIGGER gate BEFORE INSERT OR UPDATE ON `+c.table+` EXECUTE FUNCTION wait_at_gate();
				CREATE TRIGGER note AFTER INSERT OR UPDATE ON `+c.table+` EXECUTE FUNCTION note()`)
			require.NoError(t, err)
			gate, err := conn.Begin(t.Context())
			require.NoError(t, err)
			_, err = gate.Exec(t.Context(), "LOCK TABLE gate")
			require.NoError(t, err)
			first := make(chan error, 1)
			go func() {
				first <- c.p.migrate(t.Context(), databaseSettings(url+"&application_name=first"), nil, discard)
			}()
			postgrestest.WaitForLockBy(t, conn, "first", "the update did not save a version")

			// When the session that holds the migration lock ends, and a second
			// update runs.
			var ended bool
			require.NoError(t, conn.QueryRow(t.Context(), `SELECT pg_terminate_backend(pid, 60000) FROM pg_locks
				WHERE locktype = 'advisory' AND objid::bigint = $1 AND granted
					AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`, migrationLockID).Scan(&ended))
			require.True(t, ended)
			second := make(chan error, 1)
			go func() {
				second <- c.p.migrate(t.Context(), databaseSettings(url+"&application_name=second"), nil, discard)
			}()
			require.NoError(t, gate.Rollback(t.Context()))

			// Then only the second one saved versions.
			require.ErrorContains(t, postgrestest.Receive(t, first, "the first update did not end"), "terminating connection")
			require.NoError(t, postgrestest.Receive(t, second, "the second update did not end"))
			var savedBy []string
			require.NoError(t, conn.QueryRow(t.Context(), "SELECT array_agg(DISTINCT session) FROM saved").Scan(&savedBy))
			assert.Equal(t, []string{"second"}, savedBy)
			assert.Equal(t, newestOf(t, c.p), savedState(t, url).applied)
			assert.Equal(t, workflowTables, workflowTablesVersion(t, conn))
			// And a later start still finds a database it can use.
			require.NoError(t, c.p.migrate(t.Context(), databaseSettings(url), nil, discard))
			require.NoError(t, openAs(t, c.p, url))
		})
	}
}

// An update whose session could not be set up, e.g. on a PostgreSQL that
// refuses a setting, or could not read the server's version or the database's
// encoding, or could not ask for the migration lock, stops with PostgreSQL's
// reason, also when it has nothing to do: without the settings a vanished
// machine would keep the lock, and what it could not read it cannot judge.
func TestMigrateRefusedBySession(t *testing.T) {
	for name, refused := range map[string]string{
		"limit on an idle transaction":    "idle_in_transaction_session_timeout",
		"keepalives":                      "tcp_keepalives_idle",
		"check of the client":             "client_connection_check_interval",
		"reading the server's version":    "server_version_num",
		"reading the database's encoding": "pg_encoding_to_char",
		"asking for the migration lock":   "pg_try_advisory_lock",
	} {
		t.Run(name, func(t *testing.T) {
			// Given an up-to-date database that refuses one call.
			url := postgrestest.Migrated(t)
			conn, err := pgx.Connect(t.Context(), url)
			require.NoError(t, err)
			defer conn.Close(context.Background())
			_, err = conn.Exec(t.Context(), trapped(fmt.Sprintf(`
				CREATE FUNCTION trap.refuse(called text) RETURNS void LANGUAGE plpgsql AS $$
					BEGIN IF called = '%s' THEN RAISE EXCEPTION 'refused: %%', called; END IF; END $$;
				CREATE FUNCTION trap.set_config(name text, value text, local boolean) RETURNS text LANGUAGE plpgsql AS $$
					BEGIN PERFORM trap.refuse(name); RETURN pg_catalog.set_config(name, value, local); END $$;
				CREATE FUNCTION trap.current_setting(name text) RETURNS text LANGUAGE plpgsql AS $$
					BEGIN PERFORM trap.refuse(name); RETURN pg_catalog.current_setting(name); END $$;
				CREATE FUNCTION trap.pg_encoding_to_char(encoding integer) RETURNS name LANGUAGE plpgsql AS $$
					BEGIN PERFORM trap.refuse('pg_encoding_to_char'); RETURN pg_catalog.pg_encoding_to_char(encoding); END $$;
				CREATE FUNCTION trap.pg_try_advisory_lock(id bigint) RETURNS boolean LANGUAGE plpgsql AS $$
					BEGIN PERFORM trap.refuse('pg_try_advisory_lock'); RETURN pg_catalog.pg_try_advisory_lock(id); END $$`, refused)))
			require.NoError(t, err)

			// When
			err = thisProgram.migrate(t.Context(), databaseSettings(url), nil, discard)

			// Then
			require.ErrorContains(t, err, "refused: "+refused)
		})
	}
}

// An update that is stopped still asks to let go of the migration lock: behind
// a pooler, PostgreSQL's session, and the lock with it, can outlive the
// update's connection.
func TestMigrateStoppedUnlocks(t *testing.T) {
	// Given an update that is stopped after its file, and a database that notes
	// each call that lets go of a lock.
	url := postgrestest.Migrated(t)
	conn := connectAs(t, url, "test")
	_, err := conn.Exec(t.Context(), trapped(`CREATE TABLE trap.unlocked (id bigint);
		CREATE FUNCTION trap.pg_advisory_unlock(id bigint) RETURNS boolean LANGUAGE plpgsql AS $$ BEGIN
			INSERT INTO trap.unlocked VALUES (id); RETURN pg_catalog.pg_advisory_unlock(id);
		END $$`))
	require.NoError(t, err)
	next := laterProgram(t, release{"v0.1.0", newestOf(t, thisProgram)}, addFirst)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()

	// When
	err = next.migrate(ctx, databaseSettings(url), nil, slog.New(lineHandler{slog.DiscardHandler, "applied migration", stop}))

	// Then
	require.ErrorContains(t, err, "context canceled")
	var unlocked []int64
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT array_agg(id) FROM trap.unlocked").Scan(&unlocked))
	assert.Equal(t, []int64{migrationLockID}, unlocked)
}

// A finished update asks to let go of the migration lock and, when PostgreSQL
// does not answer that, still ends without an error, with the lock free.
func TestMigrateSlowUnlock(t *testing.T) {
	// Given a database whose function that lets go of a lock waits for a table
	// the test holds.
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	_, err = conn.Exec(t.Context(), trapped(`CREATE TABLE trap.gate ();
		CREATE FUNCTION trap.pg_advisory_unlock(bigint) RETURNS boolean LANGUAGE plpgsql AS $$ BEGIN LOCK TABLE trap.gate; RETURN true; END $$`))
	require.NoError(t, err)
	gate, err := conn.Begin(t.Context())
	require.NoError(t, err)
	_, err = gate.Exec(t.Context(), "LOCK TABLE trap.gate")
	require.NoError(t, err)
	next := laterProgram(t, release{"v0.1.0", newestOf(t, thisProgram)}, addFirst)

	// When
	migrated := make(chan error, 1)
	go func() { migrated <- next.migrate(t.Context(), databaseSettings(url), nil, discard) }()
	postgrestest.WaitForLockBy(t, conn, migrateName, "the update did not ask to let go of the lock")

	// Then
	require.NoError(t, postgrestest.Receive(t, migrated, "the update did not end"))
	var free bool
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT pg_try_advisory_lock($1)", migrationLockID).Scan(&free))
	assert.True(t, free)
}
