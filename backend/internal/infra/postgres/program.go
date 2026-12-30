package postgres

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"

	"amplop/internal/infra/postgres/sqlc"
)

// migrations holds the SQL files Goose applies, ordered by their number
// prefix, e.g. 00002_create_accounts.sql. They are built into the binary.
//
//go:embed migrations/*.sql
var migrations embed.FS

// program is what amplop knows of itself when it opens a database.
type program struct {
	// files holds the program's migrations in the folder migrations.
	files fs.FS
	// previous is [previousRelease] in the program that ships.
	previous release
	// installFirst is [installFirst] in the program that ships.
	installFirst []release
	// postgresMajor is [postgresMajor] in the program that ships.
	postgresMajor int
}

// thisProgram is the program that runs.
//
// DESIGN: a program is a value, so a test can run the same code as another
// release: these files and made-up later ones, with facts of its own.
var thisProgram = program{files: migrations, previous: previousRelease, installFirst: installFirst, postgresMajor: postgresMajor}

// newProvider returns Goose's provider of p's migrations on db. It takes no
// lock: [Migrate] holds one while it applies them, and a check only lists
// them.
func (p program) newProvider(db *sql.DB) (*goose.Provider, error) {
	dir, err := fs.Sub(p.files, "migrations")
	if err != nil {
		return nil, err
	}
	return goose.NewProvider(goose.DialectPostgres, db, dir)
}

// newestMigration returns the number of the newest migration provider knows.
func newestMigration(provider *goose.Provider) int64 {
	// Goose sorts them, and makes no provider without one.
	sources := provider.ListSources()
	return sources[len(sources)-1].Version
}

// databaseState is what a program reads in a database to know whether it may
// run on it.
type databaseState struct {
	name string
	// applied is the number of the newest applied migration, 0 for none.
	applied int64
	// oldest is the oldest release that may run on the database, nil when no
	// release has finished updating it.
	oldest *release
	// restoreRecorded is true when a restore was recorded that amplop has not
	// prepared the database after.
	restoreRecorded bool
}

// readState reads db's state and changes nothing.
func readState(ctx context.Context, db *sql.DB) (databaseState, error) {
	state, err := queryState(ctx, db)
	if err != nil {
		// Named here: a command prints a refusal, and so this, as it is.
		return databaseState{}, fmt.Errorf("read which migrations the database has: %w", err)
	}
	return state, nil
}

// queryState is [readState] with each read's own error.
func queryState(ctx context.Context, db *sql.DB) (databaseState, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return databaseState{}, err
	}
	defer conn.Close() //nolint:errcheck // Only gives the connection back; each read reports its own result.

	// Read the name, which tables there are, whether a restore is recorded, and
	// amplop's row.
	var state databaseState
	var hasGooseTable bool
	err = conn.Raw(func(driverConn any) error {
		queries := sqlc.New(driverConn.(*stdlib.Conn).Conn())
		tables, err := queries.GetDatabaseTables(ctx, goose.DefaultTablename)
		if err != nil {
			return err
		}
		state.name, hasGooseTable = tables.Name, tables.HasGooseTable
		if tables.HasRecordedRestore {
			state.restoreRecorded, err = queries.IsRestoreRecorded(ctx)
			if err != nil {
				return err
			}
		}
		if !tables.HasOldestProgram {
			return nil
		}

		row, err := queries.GetOldestProgram(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		state.oldest = &release{newestMigration: row.NewestMigration}
		if row.Release != nil {
			state.oldest.name = *row.Release
		}
		return nil
	})
	if err != nil {
		return databaseState{}, err
	}

	// Read Goose's newest version, through its store.
	// NOTE: every read of Goose's provider makes its table first where it is
	// missing (goose v3.28.0, from its source, not documented), and a check
	// must change nothing.
	if !hasGooseTable {
		return state, nil
	}
	store, err := database.NewStore(database.DialectPostgres, goose.DefaultTablename)
	if err != nil {
		return databaseState{}, err
	}
	state.applied, err = store.GetLatestVersion(ctx, conn)
	if err != nil {
		return databaseState{}, err
	}
	return state, nil
}

// checkUpdate returns an error that says what to do if a program whose
// newest migration is newest may not update the database: a later release
// keeps it out, no release has finished updating the database and more is
// applied than the program has, or the database skipped a release of
// installFirst.
func checkUpdate(newest int64, installFirst []release, state databaseState) error {
	if state.oldest == nil {
		// No release finished an update here, so only the applied migrations
		// tell. This program can finish an update whose files it has, and
		// installs an empty database whatever installFirst holds.
		if newest < state.applied {
			return fmt.Errorf("no release has finished updating the database %q, which has migration %d, and this release's newest is %d: start the release that began the update, or give this one an empty database", state.name, state.applied, newest)
		}
		return nil
	}

	if err := checkOldest(newest, state); err != nil {
		return err
	}
	// Every one still missing, so an operator reads the whole way at once.
	var missing strings.Builder
	for _, first := range installFirst {
		if state.applied < first.newestMigration {
			missing.WriteString(first.name + ", then ")
		}
	}
	if missing.Len() > 0 {
		return fmt.Errorf("the database %q cannot be updated to this release directly: install amplop %sthis release", state.name, missing.String())
	}
	return nil
}

// checkOldest returns an error that says what to do if the database's row
// keeps out a program whose newest migration is newest.
func checkOldest(newest int64, state databaseState) error {
	if state.oldest != nil && newest < state.oldest.newestMigration {
		return fmt.Errorf("the database %q needs amplop %s or a later release: start one of those. To run this release, restore a backup from before the upgrade", state.name, state.oldest.name)
	}
	return nil
}

// checkUse returns an error that says what to do if a program whose newest
// migration is newest may not use the database as it is: it may not update
// it, has not updated it yet, or has not prepared it after a recorded
// restore.
func checkUse(newest int64, installFirst []release, state databaseState) error {
	// First, so an operator who skipped a release reads which one to start,
	// not to run a migrate that refuses.
	if err := checkUpdate(newest, installFirst, state); err != nil {
		return err
	}
	if state.oldest == nil || state.applied < newest {
		return fmt.Errorf("the database %q is not updated for this release yet: run amplop migrate, then this command again", state.name)
	}
	if state.restoreRecorded {
		return fmt.Errorf("the database %q was restored, and amplop has not prepared it for use yet: run amplop migrate, then this command again", state.name)
	}
	return nil
}

// databaseCheck returns an error that says what to do if a program whose
// newest migration is newest may not go on with a database in state:
// [checkUpdate] or [checkUse].
type databaseCheck func(newest int64, installFirst []release, state databaseState) error

// checkDatabase returns check's error for p and db.
func (p program) checkDatabase(ctx context.Context, db *sql.DB, check databaseCheck) error {
	provider, err := p.newProvider(db)
	if err != nil {
		return err
	}
	state, err := readState(ctx, db)
	if err != nil {
		return err
	}
	return check(newestMigration(provider), p.installFirst, state)
}

// raiseOldestProgram saves in db that the release before p is the oldest
// that may run on it, unless the row's number is as high already.
func (p program) raiseOldestProgram(ctx context.Context, db *sql.DB) error {
	raise := sqlc.RaiseOldestProgramParams{NewestMigration: p.previous.newestMigration}
	if p.previous.name != "" {
		raise.Release = &p.previous.name
	}
	return withQueries(ctx, db, func(queries *sqlc.Queries) error {
		return queries.RaiseOldestProgram(ctx, raise)
	})
}
