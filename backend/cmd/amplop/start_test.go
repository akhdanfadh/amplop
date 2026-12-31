package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
	// The test program runs as amplop in [TestStartTimeZone], in a zone
	// that must exist on any machine: this embeds the zone database.
	_ "time/tzdata"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/hashicorp/go-gatedio"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
)

// amplop start with no role set, as the program runs it, answers on a
// migrated database, accepts an operation that saves a job, runs that
// job, the reset link a request asked for, to its end, and leaves every
// schedule it saves active, so each fires on its own.
func TestStart(t *testing.T) {
	// Given amplop start running with no role set, on a migrated database.
	addr, url := freeAddr(t), postgrestest.Migrated(t)
	setStartEnv(t, addr, url, "")
	runStart(t, addr)

	// When a password reset link is asked for, as the web app asks.
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/api/v0/password-reset/links", strings.NewReader(`{"email":"alex@example.com"}`))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	require.NoError(t, err)

	// Then the request is accepted, its job runs to its end, and no
	// schedule is paused.
	require.Equal(t, http.StatusAccepted, response.StatusCode, string(body))
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	// A cleanup of the copy's may start a run of its own.
	var status string
	for deadline := microtime.Now().Add(10 * time.Second); status != "SUCCESS" && microtime.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
		err := conn.QueryRow(t.Context(), "SELECT status FROM dbos.workflow_status WHERE name = 'amplop.password-reset-link'").Scan(&status)
		require.NoError(t, err)
	}
	assert.Equal(t, "SUCCESS", status)
	client, err := dbosutil.NewClient(t.Context(), databaseSettings(url), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, client.Close()) })
	schedules, err := dbos.ListSchedules(client.DBOS())
	require.NoError(t, err)
	require.NotEmpty(t, schedules)
	for _, schedule := range schedules {
		assert.Equal(t, dbos.ScheduleStatusActive, schedule.Status, schedule.ScheduleName)
	}
}

// setStartEnv sets every setting amplop start reads, for a copy with no
// role set and the worker name name, "" for the default, answering at
// addr on the database at url, with a stand-in for Meilisearch and
// a content folder of its own.
func setStartEnv(t *testing.T, addr, url, name string) {
	t.Helper()
	search := searchStandIn(t)
	for variable, value := range map[string]string{
		"AMPLOP_HTTP_ADDR":            addr,
		"AMPLOP_ROLE":                 "",
		"AMPLOP_WORKER_NAME":          name,
		"AMPLOP_DATABASE_URL":         postgrestest.Address(url),
		"AMPLOP_DATABASE_PASSWORD":    postgrestest.Password(),
		"AMPLOP_PUBLIC_URL":           "https://mail.example.com",
		"AMPLOP_ENCRYPTION_KEYS":      "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=",
		"AMPLOP_MEILISEARCH_URL":      search,
		"AMPLOP_MEILISEARCH_KEY":      "a-test-master-key",
		"AMPLOP_CONTENT_FOLDER":       t.TempDir(),
		"AMPLOP_SETUP_TOKEN":          "",
		"AMPLOP_STOP_DELAY":           "",
		"AMPLOP_TRUSTED_PROXIES":      "",
		"AMPLOP_GOOGLE_CLIENT_ID":     "",
		"AMPLOP_GOOGLE_CLIENT_SECRET": "",
		"AMPLOP_GOOGLE_BASE_URL":      "",
		// pgx names the connections after it, ahead of amplop.
		"PGAPPNAME": "",
	} {
		t.Setenv(variable, value)
	}
}

// searchStandIn starts a stand-in for Meilisearch that answers what a copy
// that runs jobs asks at its start, a list holding one index that is not
// amplop's, and returns its address. A copy that touched the other index
// would fail.
func searchStandIn(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/indexes":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"results":[{"uid":"another_app"}],"offset":0,"limit":100,"total":1}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// amplop start names a missing or bad setting before opening a database,
// for the settings no other TestStart test holds: the database URL, the
// copy's name, the search index, and the content folder.
func TestStartSettings(t *testing.T) {
	const (
		url  = "postgres://u@127.0.0.1:1/amplop"
		keys = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
		site = "https://mail.example.com"
		// Nothing listens on port 1, so a copy that went on would fail
		// there instead.
		search = "http://127.0.0.1:1"
	)
	folder := t.TempDir()
	cases := map[string]struct{ url, name, site, keys, search, content, want string }{
		"no database":             {"", "", site, keys, search, folder, "AMPLOP_DATABASE_URL"},
		"bad worker name":         {url, "w 1", site, keys, search, folder, "AMPLOP_WORKER_NAME"},
		"no search URL":           {url, "", site, keys, "", folder, "AMPLOP_MEILISEARCH_URL"},
		"relative content folder": {url, "", site, keys, search, "content", "AMPLOP_CONTENT_FOLDER"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AMPLOP_HTTP_ADDR", "")
			t.Setenv("AMPLOP_ROLE", "")
			t.Setenv("AMPLOP_DATABASE_URL", c.url)
			t.Setenv("AMPLOP_WORKER_NAME", c.name)
			t.Setenv("AMPLOP_PUBLIC_URL", c.site)
			t.Setenv("AMPLOP_ENCRYPTION_KEYS", c.keys)
			t.Setenv("AMPLOP_MEILISEARCH_URL", c.search)
			t.Setenv("AMPLOP_MEILISEARCH_KEY", "a-test-master-key")
			t.Setenv("AMPLOP_CONTENT_FOLDER", c.content)

			err := run(context.Background(), []string{"start"}, discard)

			require.ErrorContains(t, err, c.want)
		})
	}
}

// Bad proxy settings stop amplop start before opening a database or
// listener.
func TestStartBadTrustedProxies(t *testing.T) {
	t.Setenv("AMPLOP_HTTP_ADDR", "")
	t.Setenv("AMPLOP_DATABASE_URL", "")
	t.Setenv("AMPLOP_SETUP_TOKEN", "")
	t.Setenv("AMPLOP_TRUSTED_PROXIES", "invalid")

	err := run(context.Background(), []string{"start"}, discard)

	require.ErrorContains(t, err, "AMPLOP_TRUSTED_PROXIES")
}

// An invalid setup token stops amplop start before it needs a database or
// a port.
func TestStartShortSetupToken(t *testing.T) {
	const token = "short-test-setup-token"
	t.Setenv("AMPLOP_HTTP_ADDR", "")
	t.Setenv("AMPLOP_DATABASE_URL", "")
	t.Setenv("AMPLOP_SETUP_TOKEN", token)

	err := run(context.Background(), []string{"start"}, discard)

	require.ErrorContains(t, err, "AMPLOP_SETUP_TOKEN")
	assert.NotContains(t, err.Error(), token)
}

// Missing or malformed keys stop amplop start before database or listener
// startup.
func TestStartEncryptionKeys(t *testing.T) {
	for _, value := range []string{"", "invalid-private-key"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("AMPLOP_HTTP_ADDR", "")
			t.Setenv("AMPLOP_SETUP_TOKEN", "")
			t.Setenv("AMPLOP_TRUSTED_PROXIES", "")
			t.Setenv("AMPLOP_PUBLIC_URL", "https://mail.example.com")
			t.Setenv("AMPLOP_DATABASE_URL", "")
			t.Setenv("AMPLOP_ENCRYPTION_KEYS", value)
			err := run(context.Background(), []string{"start"}, discard)
			require.ErrorContains(t, err, "AMPLOP_ENCRYPTION_KEYS")
			if value != "" {
				assert.NotContains(t, err.Error(), value)
			}
		})
	}
}

// A missing or unusable public URL stops amplop start before database or
// listener startup.
func TestStartPublicURL(t *testing.T) {
	for _, value := range []string{"", "http://mail.example.com", "https://mail.example.com/amplop"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("AMPLOP_HTTP_ADDR", "")
			t.Setenv("AMPLOP_SETUP_TOKEN", "")
			t.Setenv("AMPLOP_TRUSTED_PROXIES", "")
			t.Setenv("AMPLOP_DATABASE_URL", "")
			t.Setenv("AMPLOP_ENCRYPTION_KEYS", "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
			t.Setenv("AMPLOP_PUBLIC_URL", value)

			err := run(context.Background(), []string{"start"}, discard)
			require.ErrorContains(t, err, "AMPLOP_PUBLIC_URL")
		})
	}
}

// A search index that does not answer stops no copy: amplop start serves,
// and logs the failed attempt to apply the index's settings.
func TestStartSearchDown(t *testing.T) {
	addr := freeAddr(t)
	setStartEnv(t, addr, postgrestest.Migrated(t), "")
	t.Setenv("AMPLOP_MEILISEARCH_URL", "http://127.0.0.1:1")
	logs := gatedio.NewByteBuffer()

	runStartLogging(t, addr, slog.New(slog.NewTextHandler(logs, nil)))

	// The attempt runs beside the start, so it may fail after the copy
	// answers.
	failed := `msg="search settings not applied; trying again later" err="list search indexes: `
	require.Eventually(t, func() bool { return strings.Contains(logs.String(), failed) }, 10*time.Second, 10*time.Millisecond)
}

// amplop start counts time in UTC whatever the machine's zone, as its log
// times show: DBOS names each scheduled run after its time in the process's
// zone, so workers in different zones could name one hour's cleanup twice,
// and run it twice when one takes over from another.
func TestStartTimeZone(t *testing.T) {
	// Given amplop started as its own process in a zone 7 hours east of
	// UTC, as amplop start, with a database that does not answer.
	command := exec.CommandContext(t.Context(), os.Args[0], "start")
	command.Env = []string{
		runMainEnv + "=1",
		"TZ=Asia/Jakarta",
		"AMPLOP_HTTP_ADDR=127.0.0.1:0",
		"AMPLOP_DATABASE_URL=postgres://u@127.0.0.1:1/amplop",
		"AMPLOP_PUBLIC_URL=https://mail.example.com",
		"AMPLOP_ENCRYPTION_KEYS=AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=",
		"AMPLOP_MEILISEARCH_URL=http://127.0.0.1:1",
		"AMPLOP_MEILISEARCH_KEY=a-test-master-key",
		"AMPLOP_CONTENT_FOLDER=" + t.TempDir(),
	}

	// When it stops there.
	output, err := command.CombinedOutput()

	// Then the line saying why carries a UTC time.
	require.Error(t, err, "start did not fail: %s", output)
	assert.Regexp(t, `(?m)^time=\S+Z level=ERROR msg="amplop failed"`, string(output))
}

// olderVersion is the newest migration of a database that a start still has
// to update.
const olderVersion = 8

// An update that fails, or that this release refuses, ends the program with
// exit code 1, and its last line says why, so a supervisor starts it again
// and an operator reads the reason where a log ends.
func TestStartUpdateFails(t *testing.T) {
	cases := map[string]struct {
		url        func(t *testing.T) string
		statements string // run on the database before the start
		want       string // a part of the last line's err
	}{
		"a migration that fails": {
			url: func(t *testing.T) string { return postgrestest.MigratedTo(t, olderVersion) },
			// Goose adds a row for the file it applies, in the file's own
			// transaction.
			statements: `CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'the disk is full'; END $$;
				CREATE TRIGGER refuse BEFORE INSERT ON goose_db_version FOR EACH ROW EXECUTE FUNCTION refuse()`,
			want: "the disk is full",
		},
		"a database that needs a later release": {
			url:        func(t *testing.T) string { return postgrestest.Migrated(t) },
			statements: "UPDATE oldest_program SET newest_migration = 1000000, release = 'v9.8.7'",
			want:       "needs amplop v9.8.7 or a later release",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			// Given
			url := c.url(t)
			conn, err := pgx.Connect(t.Context(), url)
			require.NoError(t, err)
			defer conn.Close(context.Background())
			_, err = conn.Exec(t.Context(), c.statements)
			require.NoError(t, err)
			setStartEnv(t, freeAddr(t), url, "")

			// When amplop starts as its own process.
			command := exec.CommandContext(t.Context(), os.Args[0], "start")
			command.Env = append(os.Environ(), runMainEnv+"=1")
			output, err := command.CombinedOutput()

			// Then
			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit, "start did not fail: %s", output)
			assert.Equal(t, 1, exit.ExitCode())
			lines := strings.Split(strings.TrimSpace(string(output)), "\n")
			last := lines[len(lines)-1]
			assert.Contains(t, last, `level=ERROR msg="amplop failed" err=`)
			assert.Contains(t, last, c.want)
		})
	}
}

// amplop start names its own connections in pg_stat_activity after its
// role and name, its DBOS client's and DBOS worker's after the same and
// "dbos client" or "dbos worker", and the connection holding its name's
// lock after the name, so an operator tells copies apart, unless the
// database URL names them itself.
func TestStartApplicationName(t *testing.T) {
	cases := map[string]struct {
		name, query string
		want        []string
		not         string
	}{
		"default":        {"", "", []string{"amplop all worker", "amplop all worker dbos client", "amplop all worker dbos worker", "amplop name-lock worker"}, ""},
		"named":          {"w1", "", []string{"amplop all w1", "amplop all w1 dbos client", "amplop all w1 dbos worker", "amplop name-lock w1"}, ""},
		"set in the URL": {"", "&application_name=mail-api", []string{"mail-api"}, "amplop all worker"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			// Given amplop start running on a database whose URL may name
			// its connections.
			addr, url := freeAddr(t), postgrestest.Migrated(t)
			setStartEnv(t, addr, url+c.query, c.name)
			runStart(t, addr)

			// When the database lists its sessions.
			names := applicationNames(t, url)

			// Then amplop start's own connections carry the names.
			assert.Subset(t, names, c.want)
			if c.not != "" {
				assert.NotContains(t, names, c.not)
			}
		})
	}
}

// amplop start fails on a busy address before it opens the database, and
// logs only its version.
func TestStartBusyPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { listener.Close() })
	setStartEnv(t, listener.Addr().String(), "postgres://u@127.0.0.1:1/amplop", "")
	var out bytes.Buffer

	err = run(t.Context(), []string{"start"}, slog.New(slog.NewTextHandler(&out, nil)))

	require.ErrorIs(t, err, syscall.EADDRINUSE)
	assert.Equal(t, 1, strings.Count(out.String(), "\n"), out.String())
	assert.Contains(t, out.String(), `msg="starting amplop"`)
}
