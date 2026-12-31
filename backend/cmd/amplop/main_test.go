package main

import (
	"bytes"
	"context"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

var discard = slog.New(slog.DiscardHandler)

// runMainEnv names the variable that makes the test program run [main]
// instead of the tests, so a test can start amplop as its own process. Set to
// withLibraryLine, amplop has one command more, libraryLine.
const (
	runMainEnv      = "AMPLOP_TEST_RUN_MAIN"
	withLibraryLine = "with-library-line"
	libraryLine     = "write-library-line" // writes to Go's standard logger, as a library does
)

// TestMain runs [main] when [runMainEnv] is set, and otherwise starts
// PostgreSQL for the package's tests, though only some take a database.
func TestMain(m *testing.M) {
	if value := os.Getenv(runMainEnv); value != "" {
		if value == withLibraryLine {
			commands = append(commands, command{name: libraryLine, run: func(context.Context, []string, *slog.Logger) error {
				log.Print("secret text")
				return nil
			}})
		}
		main()
		os.Exit(0)
	}
	postgrestest.Main(m, postgrestest.Options{
		Up: func(ctx context.Context, dbURL string, logger *slog.Logger) error {
			return postgres.Migrate(ctx, databaseSettings(dbURL), nil, logger)
		},
		DownTo: func(ctx context.Context, dbURL string, version int64) error {
			return postgres.DownTo(ctx, databaseSettings(dbURL), version)
		},
	})
}

// databaseSettings returns the kit's database at dbURL as amplop's
// settings, its password apart from the address.
func databaseSettings(dbURL string) postgres.Settings {
	return postgres.Settings{URL: postgrestest.Address(dbURL), Password: sensitive.NewText(postgrestest.Password())}
}

// runStart runs amplop start until the test ends, and fails the test if
// it stops before it is ready at addr, with its error, or does not stop
// cleanly once the test ends.
func runStart(t *testing.T, addr string) {
	t.Helper()
	runStartLogging(t, addr, discard)
}

// runStartLogging runs amplop start as [runStart] does, logging to logger.
func runStartLogging(t *testing.T, addr string, logger *slog.Logger) {
	t.Helper()
	launchStart(t, addr, logger)()
}

// launchStart runs amplop start as [runStartLogging] does, but returns at
// once, with the function that waits until it is ready.
func launchStart(t *testing.T, addr string, logger *slog.Logger) (waitReady func()) {
	t.Helper()
	done := make(chan error, 1)
	// The test's context ends just before its cleanups run.
	go func() { done <- run(t.Context(), []string{"start"}, logger) }()
	stopped := false
	t.Cleanup(func() {
		if stopped {
			return
		}
		// Past a stop's longest time (README.md, "Timeouts and shutdown").
		select {
		case err := <-done:
			assert.NoError(t, err, "start did not stop cleanly")
		case <-time.After(15 * time.Second):
			t.Errorf("start did not stop")
		}
	})

	return func() {
		t.Helper()
		client := &http.Client{Timeout: time.Second}
		for deadline := microtime.Now().Add(10 * time.Second); microtime.Now().Before(deadline); {
			select {
			case err := <-done:
				stopped = true
				require.FailNow(t, "start stopped before it was ready", "%v", err)
			default:
			}
			response, err := client.Get("http://" + addr + "/api/v0/ready")
			if err == nil {
				response.Body.Close()
				if response.StatusCode == http.StatusOK {
					return
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		require.FailNow(t, "start did not become ready")
	}
}

// freeAddr returns a loopback address with a port nothing listens on.
func freeAddr(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()

	return listener.Addr().String()
}

func TestRunUsage(t *testing.T) {
	// No arguments, an unknown word, one argument too few, one too many, and
	// an option the command does not take.
	cases := [][]string{nil, {"unknown"}, {"export-openapi"}, {"export-openapi", "a", "b"}, {"export-openapi", "--missing/openapi.json"}, {"clear-limits", "--remove-system-email"}}
	for _, args := range cases {
		err := run(context.Background(), args, discard)
		require.ErrorIs(t, err, errUsage, "run(%q)", args)
	}
}

// wantUsage is the usage text, one command per line.
const wantUsage = `usage:
  amplop start
  amplop migrate
  amplop record-restore
  amplop start-maintenance
  amplop end-maintenance
  amplop check-health
  amplop check-ready
  amplop export-openapi <path>
  amplop recover-admin [--remove-system-email] <email>
  amplop clear-limits
  amplop rebuild-search
`

// Every command's name follows the naming rule on [commands], no two
// commands share a name, and the usage text lists them all.
func TestCommandNames(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range commands {
		assert.True(t, validName(c.name), "%q: a name is lower-case words joined by single hyphens", c.name)
		assert.False(t, seen[c.name], "%q is listed twice", c.name)
		seen[c.name] = true
	}
	assert.Equal(t, wantUsage, usage())
}

// validName reports whether name is lower-case words joined by single
// hyphens, e.g. "check-health".
func validName(name string) bool {
	for word := range strings.SplitSeq(name, "-") {
		// An empty word means "", "-x", "x-" or "a--b".
		if word == "" || strings.ContainsFunc(word, func(r rune) bool { return r < 'a' || r > 'z' }) {
			return false
		}
	}
	return true
}

// A command line no command takes prints the usage text, not a log line,
// and fails.
func TestMainUsage(t *testing.T) {
	// Given amplop started as its own process with an unknown command.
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
	assert.Equal(t, wantUsage, stderr.String())
}

// What a library writes to Go's standard logger, in any command, reaches the
// log without its text.
func TestMainLibraryLine(t *testing.T) {
	// Given amplop started as its own process with a command that writes
	// there.
	command := exec.CommandContext(t.Context(), os.Args[0], libraryLine)
	command.Env = append(os.Environ(), runMainEnv+"="+withLibraryLine)
	var stderr strings.Builder
	command.Stderr = &stderr

	// When it runs.
	err := command.Run()

	// Then the log says where the line came from, not what it said.
	require.NoError(t, err)
	assert.Contains(t, stderr.String(), `level=WARN msg="library log line withheld"`)
	assert.NotContains(t, stderr.String(), "secret")
}

// applicationNames returns the application_name of every other session on
// the database at url.
func applicationNames(t *testing.T, url string) []string {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())

	rows, err := conn.Query(t.Context(), "SELECT application_name FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()")
	require.NoError(t, err)
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return names
}

// amplop start and amplop migrate log the version first, also when they
// then fail, here for want of a setting.
func TestVersionLogged(t *testing.T) {
	for _, test := range []struct{ name, version, want string }{
		{"a release logs its version", "v0.2.0", "version=v0.2.0"},
		{"any other build says it is no release", "", "version=unreleased"},
	} {
		for _, command := range []string{"start", "migrate"} {
			t.Run(command+": "+test.name, func(t *testing.T) {
				// Given a build of that version, and no settings.
				built := version
				version = test.version
				t.Cleanup(func() { version = built })
				t.Setenv("AMPLOP_PUBLIC_URL", "")
				t.Setenv("AMPLOP_DATABASE_URL", "")
				var out bytes.Buffer

				// When the command runs.
				err := run(t.Context(), []string{command}, slog.New(slog.NewTextHandler(&out, nil)))

				// Then it fails, and its first line says the version.
				require.Error(t, err)
				first, _, _ := strings.Cut(out.String(), "\n")
				require.Contains(t, first, `msg="starting amplop" `+test.want)
			})
		}
	}
}
