package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/seed"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// runMainEnv names the variable that makes the test program run [main]
// instead of the tests, so a test can start the tool as its own process.
const runMainEnv = "AMPLOP_TEST_RUN_MAIN"

// TestMain runs [main] when [runMainEnv] is set, and otherwise starts
// PostgreSQL for the package's tests.
func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) != "" {
		commit = "test" // A test's build names none.
		main()
		os.Exit(0)
	}
	postgrestest.Main(m, postgrestest.Options{
		Up: func(ctx context.Context, dbURL string, logger *slog.Logger) error {
			return postgres.Migrate(ctx, databaseSettings(postgrestest.Address(dbURL)), nil, logger)
		},
	})
}

// databaseSettings returns the settings of the kit's database at address,
// which holds no password.
func databaseSettings(address string) postgres.Settings {
	return postgres.Settings{URL: address, Password: sensitive.NewText(postgrestest.Password())}
}

// A command the tool does not have prints the usage text, and fails.
func TestMainUsage(t *testing.T) {
	// Given the tool started as its own process with an unknown command.
	command := exec.CommandContext(t.Context(), os.Args[0], "unknown")
	command.Env = append(os.Environ(), runMainEnv+"=1")
	var stderr strings.Builder
	command.Stderr = &stderr

	// When it runs.
	err := command.Run()

	// Then it exits 1 and prints only the usage text.
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	assert.Equal(t, 1, exit.ExitCode())
	assert.Equal(t, usage+"\n", stderr.String())
}

// The numbers come from a named size alone, or from all three options, and
// gigabytes are the bytes they say, to the last one. The size try alone has
// made-up words, not its numbers.
func TestParseNumbers(t *testing.T) {
	for name, row := range map[string]struct {
		args []string
		want seed.Numbers // the zero value for a refusal
	}{
		"try is 5 members, each with 300 messages and 0.01 GB": {[]string{"--size", "try"}, seed.Numbers{Members: 5, Messages: 300, Bytes: 10_000_000}},
		"try's numbers are taken":                              {[]string{"--members", "5", "--messages", "300", "--gigabytes", "0.01"}, seed.Numbers{Members: 5, Messages: 300, Bytes: 10_000_000}},
		// The two sizes a record names. Another number here makes other mail
		// under the same name.
		"laptop is 5 members, each with 2,000 messages and 0.2 GB":  {[]string{"--size", "laptop"}, seed.Numbers{Members: 5, Messages: 2_000, Bytes: 200_000_000}},
		"target is 5 members, each with 100,000 messages and 10 GB": {[]string{"--size", "target"}, seed.Numbers{Members: 5, Messages: 100_000, Bytes: 10_000_000_000}},
		"all three numbers are taken":                               {[]string{"--members", "2", "--messages", "30000", "--gigabytes", "3"}, seed.Numbers{Members: 2, Messages: 30_000, Bytes: 3_000_000_000}},
		"part of a gigabyte is taken to the byte":                   {[]string{"--members", "1", "--messages", "1", "--gigabytes", "4.1"}, seed.Numbers{Members: 1, Messages: 1, Bytes: 4_100_000_000}},
		"no options are refused":                                    {nil, seed.Numbers{}},
		"an unknown size is refused":                                {[]string{"--size", "huge"}, seed.Numbers{}},
		"a size with members is refused":                            {[]string{"--size", "laptop", "--members", "2"}, seed.Numbers{}},
		"a size with messages is refused":                           {[]string{"--size", "laptop", "--messages", "2"}, seed.Numbers{}},
		"a size with gigabytes is refused":                          {[]string{"--size", "laptop", "--gigabytes", "2"}, seed.Numbers{}},
		"numbers without members are refused":                       {[]string{"--messages", "1", "--gigabytes", "1"}, seed.Numbers{}},
		"numbers without messages are refused":                      {[]string{"--members", "1", "--gigabytes", "1"}, seed.Numbers{}},
		"numbers without gigabytes are refused":                     {[]string{"--members", "1", "--messages", "1"}, seed.Numbers{}},
		"fewer than no members are refused":                         {[]string{"--members", "-1", "--messages", "1", "--gigabytes", "1"}, seed.Numbers{}},
		"gigabytes below 0 are refused":                             {[]string{"--members", "1", "--messages", "1", "--gigabytes", "-1"}, seed.Numbers{}},
		"part of a byte is refused":                                 {[]string{"--members", "1", "--messages", "1", "--gigabytes", "0.0000000001"}, seed.Numbers{}},
		"more bytes than 63 bits count are refused":                 {[]string{"--members", "1", "--messages", "1", "--gigabytes", "10000000000"}, seed.Numbers{}},
		"a word for a number is refused":                            {[]string{"--members", "two", "--messages", "1", "--gigabytes", "1"}, seed.Numbers{}},
		"an unknown option is refused":                              {[]string{"--size", "laptop", "--fast"}, seed.Numbers{}},
		"a word after the options is refused":                       {[]string{"--size", "laptop", "now"}, seed.Numbers{}},
	} {
		t.Run(name, func(t *testing.T) {
			got, words, err := parseNumbers(row.args)

			if row.want == (seed.Numbers{}) {
				require.ErrorIs(t, err, errUsage)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, row.want, got)
			assert.Equal(t, slices.Contains(row.args, "try"), words == seed.MadeUpWords, "made-up words")
		})
	}
}

func TestRunUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"unknown"}, {"fill"}, {"change-mail", "--size", "laptop"}} {
		require.ErrorIs(t, run(t.Context(), args), errUsage, "run(%q)", args)
	}
}

// useStack points the settings at a new database, a new content folder, and
// a file that is no archive, and returns the content folder.
func useStack(t *testing.T) string {
	t.Helper()
	archive := filepath.Join(t.TempDir(), "archive")
	require.NoError(t, os.WriteFile(archive, []byte("Not found"), 0o600))
	folder := t.TempDir()
	t.Setenv("AMPLOP_DATABASE_URL", postgrestest.Address(postgrestest.Migrated(t)))
	t.Setenv("AMPLOP_DATABASE_PASSWORD", postgrestest.Password())
	t.Setenv("AMPLOP_CONTENT_FOLDER", folder)
	t.Setenv(envArchive, archive)
	built := commit
	commit = "test"
	t.Cleanup(func() { commit = built })
	return folder
}

// Each command reaches the stack and the archive the settings name, prints
// its progress, and ends with the reason it does nothing there.
func TestRun(t *testing.T) {
	for name, c := range map[string]struct {
		args    []string
		want    string
		printed string
	}{
		"fill reads the archive":      {[]string{"fill", "--size", "laptop"}, "is not the Enron archive", "Reading the texts.\n"},
		"change-mail reads the stack": {[]string{"change-mail"}, "no finished seeding to change", ""},
	} {
		t.Run(name, func(t *testing.T) {
			folder := useStack(t)
			output, err := os.Create(filepath.Join(t.TempDir(), "output"))
			require.NoError(t, err)
			defer output.Close()
			standard := os.Stdout
			os.Stdout = output
			defer func() { os.Stdout = standard }()

			err = run(t.Context(), c.args)

			require.ErrorContains(t, err, c.want)
			printed, err := os.ReadFile(output.Name())
			require.NoError(t, err)
			assert.Equal(t, c.printed, string(printed))
			assert.NoFileExists(t, filepath.Join(folder, "seed.json"))
		})
	}
}

// Made-up words need no archive. A fill of them comes as far as the members'
// password, whose place is taken here, so that no mail is made.
func TestRunFillWithoutArchive(t *testing.T) {
	folder := useStack(t)
	t.Setenv(envArchive, "")
	require.NoError(t, os.Mkdir(filepath.Join(folder, "seed-password"), 0o700))

	err := run(t.Context(), []string{"fill", "--size", "try"})

	require.ErrorContains(t, err, "seed-password")
}

// The stack says whether a change needs the archive: made-up words are
// changed without one, and any other mail names the setting that is missing.
func TestRunChangeWithoutArchive(t *testing.T) {
	for name, c := range map[string]struct {
		words seed.Words
		want  error
	}{
		"made-up words":      {seed.MadeUpWords, nil},
		"an archive's words": {seed.ArchiveWords, errArchiveUnset},
	} {
		t.Run(name, func(t *testing.T) {
			// Given a small seeding, and no archive named.
			folder := useStack(t)
			t.Setenv(envArchive, "")
			db, err := postgres.Open(t.Context(), databaseSettings(os.Getenv("AMPLOP_DATABASE_URL")), "amplop test")
			require.NoError(t, err)
			defer db.Close()
			texts := make([]seed.Text, 100)
			for i := range texts {
				texts[i] = seed.Text{Subject: fmt.Sprint("Subject ", i), Body: fmt.Sprint("letter ", i)}
			}
			seeder, err := seed.New(db, seed.Settings{
				ContentFolder: folder, Commit: "test", Now: microtime.Now, Progress: io.Discard,
				Archive: seed.Source{SHA256: "of these texts", Read: func() ([]seed.Text, error) { return texts, nil }},
			})
			require.NoError(t, err)
			require.NoError(t, seeder.Fill(t.Context(), seed.Numbers{Members: 1, Messages: 30, Bytes: 1_500_000}, c.words))

			// When its mail is changed.
			err = run(t.Context(), []string{"change-mail"})

			// Then
			require.ErrorIs(t, err, c.want)
		})
	}
}

// A new stack is filled before amplop first starts, so the tool makes the
// tables of an empty database itself. It logs the update, which can wait for
// another one with no limit, on standard error.
func TestRunEmptyDatabase(t *testing.T) {
	// Given a database that nothing has updated.
	useStack(t)
	t.Setenv("AMPLOP_DATABASE_URL", postgrestest.Address(postgrestest.Empty(t)))
	log, err := os.Create(filepath.Join(t.TempDir(), "log"))
	require.NoError(t, err)
	defer log.Close()
	standard := os.Stderr
	os.Stderr = log
	defer func() { os.Stderr = standard }()

	// When the tool fills it from a file that is no archive.
	err = run(t.Context(), []string{"fill", "--size", "laptop"})

	// Then it has made the tables, and gone on to read the archive.
	require.ErrorContains(t, err, "is not the Enron archive")
	db, err := postgres.Open(t.Context(), databaseSettings(os.Getenv("AMPLOP_DATABASE_URL")), "amplop test")
	require.NoError(t, err)
	defer db.Close()
	var members int
	require.NoError(t, db.QueryRow(t.Context(), "SELECT count(*) FROM users").Scan(&members))
	assert.Zero(t, members)
	logged, err := os.ReadFile(log.Name())
	require.NoError(t, err)
	assert.Contains(t, string(logged), `msg="applied migration"`)
}

// A database the tool cannot update ends the run with the update's own error,
// before anything else is tried on it.
func TestRunFailedUpdate(t *testing.T) {
	// Given an empty database whose sessions may only read.
	useStack(t)
	empty := postgrestest.Empty(t)
	db, err := pgxpool.New(t.Context(), empty)
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(t.Context(), "DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_read_only = on', current_database()); END $$")
	require.NoError(t, err)
	t.Setenv("AMPLOP_DATABASE_URL", postgrestest.Address(empty))

	// When
	err = run(t.Context(), []string{"fill", "--size", "laptop"})

	// Then
	require.ErrorContains(t, err, "in a read-only transaction")
}

// Two runs never work on one stack: the second would replace the password of
// the members the first one makes.
func TestRunRefusedBesideAnother(t *testing.T) {
	// Given a run's lock on the database.
	folder := useStack(t)
	database := databaseSettings(os.Getenv("AMPLOP_DATABASE_URL"))
	lock, err := postgres.HoldLock(t.Context(), database, "amplop test", lockKey)
	require.NoError(t, err)
	defer lock.Release()

	for _, args := range [][]string{{"fill", "--size", "laptop"}, {"change-mail"}} {
		// When another command starts.
		err := run(t.Context(), args)

		// Then it is refused, before it makes anything.
		require.ErrorIs(t, err, errRuns, "run(%q)", args)
		assert.NoDirExists(t, filepath.Join(folder, "amplop-content"))
	}
}

// Each command refuses a database a later release keeps this one out of,
// with what to do, and makes nothing in the content folder.
func TestRunRefusesLaterRelease(t *testing.T) {
	for _, args := range [][]string{{"fill", "--size", "laptop"}, {"change-mail"}} {
		t.Run(args[0], func(t *testing.T) {
			// Given a database that needs a later release.
			folder := useStack(t)
			db, err := postgres.Open(t.Context(), databaseSettings(os.Getenv("AMPLOP_DATABASE_URL")), "amplop test")
			require.NoError(t, err)
			defer db.Close()
			_, err = db.Exec(t.Context(), "UPDATE oldest_program SET newest_migration = 1000000, release = 'v9.8.7'")
			require.NoError(t, err)

			// When the command runs.
			err = run(t.Context(), args)

			// Then
			require.ErrorContains(t, err, "needs amplop v9.8.7 or a later release")
			assert.NoDirExists(t, filepath.Join(folder, "amplop-content"))
		})
	}
}

// The tool does not know what the areas do after a restore, so it refuses a
// restored database that amplop has not prepared, and leaves it as it is.
func TestRunRefusesRestoredDatabase(t *testing.T) {
	// Given
	folder := useStack(t)
	db, err := postgres.Open(t.Context(), databaseSettings(os.Getenv("AMPLOP_DATABASE_URL")), "amplop test")
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, postgres.RecordRestore(t.Context(), db, microtime.Now()))

	// When
	err = run(t.Context(), []string{"fill", "--size", "laptop"})

	// Then
	require.ErrorContains(t, err, "was restored, and only amplop itself can prepare it for use")
	assert.NoDirExists(t, filepath.Join(folder, "amplop-content"))
	var waiting int
	require.NoError(t, db.QueryRow(t.Context(), "SELECT count(*) FROM recorded_restore").Scan(&waiting))
	assert.Equal(t, 1, waiting)
}

// lockMembers keeps the table of members locked until the test ends, so a
// run on the test's stack waits when it looks at them. It returns a pool on
// that stack's database.
func lockMembers(t *testing.T) *pgxpool.Pool {
	t.Helper()
	db, err := postgres.Open(t.Context(), databaseSettings(os.Getenv("AMPLOP_DATABASE_URL")), "amplop test")
	require.NoError(t, err)
	t.Cleanup(db.Close)
	tx, err := db.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { tx.Rollback(context.WithoutCancel(t.Context())) }) //nolint:errcheck // Only frees the lock.
	_, err = tx.Exec(t.Context(), "LOCK TABLE users IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	return db
}

// awaitRun returns once a run waits for the lock of [lockMembers].
func awaitRun(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	require.Eventually(t, func() bool {
		var waits bool
		err := db.QueryRow(t.Context(), `SELECT EXISTS (SELECT FROM pg_stat_activity
			WHERE datname = current_database() AND application_name = 'amplop-seed' AND wait_event_type = 'Lock')`).Scan(&waits)
		return assert.NoError(t, err) && waits
	}, 30*time.Second, 10*time.Millisecond)
}

// Ctrl+C and docker stop ask the tool to end: it ends by itself, so it says
// why, and lets go of its lock.
func TestMainStopped(t *testing.T) {
	for _, signal := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(signal.String(), func(t *testing.T) {
			// Given the tool as its own process, waiting for the members.
			useStack(t)
			db := lockMembers(t)
			ctx, kill := context.WithTimeout(t.Context(), time.Minute)
			defer kill()
			command := exec.CommandContext(ctx, os.Args[0], "fill", "--size", "laptop")
			command.Env = append(os.Environ(), runMainEnv+"=1")
			var stderr strings.Builder
			command.Stderr = &stderr
			require.NoError(t, command.Start())
			awaitRun(t, db)

			// When it gets the signal.
			require.NoError(t, command.Process.Signal(signal))

			// Then it exits 1, where the signal would have ended it without a
			// code.
			var exit *exec.ExitError
			require.ErrorAs(t, command.Wait(), &exit)
			assert.Equal(t, 1, exit.ExitCode(), exit)
			assert.Contains(t, stderr.String(), context.Canceled.Error())
		})
	}
}

// A second Ctrl+C ends the tool at once, also while it is busy with what
// does not listen to the first, e.g. reading the archive.
func TestMainStoppedTwice(t *testing.T) {
	// Given the tool as its own process, opening an archive that never opens:
	// a named pipe nobody writes to.
	useStack(t)
	archive := filepath.Join(t.TempDir(), "pipe")
	require.NoError(t, syscall.Mkfifo(archive, 0o600))
	t.Setenv(envArchive, archive)
	ctx, kill := context.WithTimeout(t.Context(), 30*time.Second)
	defer kill()
	command := exec.CommandContext(ctx, os.Args[0], "fill", "--size", "laptop")
	command.Env = append(os.Environ(), runMainEnv+"=1")
	stdout, err := command.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, command.Start())
	printed, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "Reading the texts.\n", printed)

	// When it gets the signal again and again: it hears the first a moment
	// after that arrives, so the second alone could come too soon.
	ended := make(chan error, 1)
	go func() { ended <- command.Wait() }()
	again := time.NewTicker(10 * time.Millisecond)
	defer again.Stop()
	for running := true; running; {
		select {
		case err = <-ended:
			running = false
		case <-again.C:
			command.Process.Signal(syscall.SIGINT) //nolint:errcheck // Fails only once the process ended.
		}
	}

	// Then the signal ended it, not the test's deadline, which kills.
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	status, ok := exit.Sys().(syscall.WaitStatus)
	require.True(t, ok)
	assert.True(t, status.Signaled(), exit)
	assert.Equal(t, syscall.SIGINT, status.Signal(), exit)
}

// A run holds its lock while it works, and ends when it loses it, e.g. since
// the database restarted: another run may work on the stack from then on.
func TestRunLosesLock(t *testing.T) {
	// Given a run that waits for the members, which the test keeps locked.
	folder := useStack(t)
	db := lockMembers(t)
	ended := make(chan error, 1)
	go func() { ended <- run(t.Context(), []string{"fill", "--size", "laptop"}) }()
	awaitRun(t, db)
	_, err := postgres.HoldLock(t.Context(), databaseSettings(os.Getenv("AMPLOP_DATABASE_URL")), "amplop test", lockKey)
	require.ErrorIs(t, err, postgres.ErrLockHeld)

	// When the lock's session ends.
	var sessions int
	require.NoError(t, db.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE pg_terminate_backend(pid)) FROM pg_stat_activity
		WHERE datname = current_database() AND application_name = 'amplop-seed lock'`).Scan(&sessions))
	require.Equal(t, 1, sessions)

	// Then the run ends and says why.
	select {
	case err := <-ended:
		require.ErrorIs(t, err, errLockLost)
	case <-time.After(30 * time.Second): // Well over the pings a loss is seen by.
		require.Fail(t, "the run goes on without its lock")
	}
	assert.NoFileExists(t, filepath.Join(folder, "seed.json"))
}

// A setting that is missing or wrong is named, before the tool makes
// anything in the content folder.
func TestRunSettings(t *testing.T) {
	for name, value := range map[string]string{
		envArchive:              "",
		"AMPLOP_DATABASE_URL":   "",
		"AMPLOP_CONTENT_FOLDER": ".", // Relative, and there.
	} {
		t.Run(name, func(t *testing.T) {
			folder := useStack(t)
			t.Chdir(folder)
			t.Setenv(name, value)

			err := run(t.Context(), []string{"fill", "--size", "laptop"})

			require.ErrorContains(t, err, name)
			assert.NoDirExists(t, filepath.Join(folder, "amplop-content"))
		})
	}

	t.Run("a database that does not answer", func(t *testing.T) {
		folder := useStack(t)
		t.Setenv("AMPLOP_DATABASE_PASSWORD", "wrong")

		err := run(t.Context(), []string{"fill", "--size", "laptop"})

		require.ErrorContains(t, err, "password authentication failed")
		assert.NoDirExists(t, filepath.Join(folder, "amplop-content"))
	})

	t.Run("a build without its commit", func(t *testing.T) {
		folder := useStack(t)
		commit = ""

		err := run(t.Context(), []string{"fill", "--size", "laptop"})

		require.ErrorContains(t, err, "does not know its commit")
		assert.NoDirExists(t, filepath.Join(folder, "amplop-content"))
	})
}
