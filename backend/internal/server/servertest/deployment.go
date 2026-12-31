package servertest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/hashicorp/go-gatedio"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/config"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/mailapi"
	"amplop/internal/mail/provider/google/googleemulator"
	"amplop/internal/mail/search/meilisearch"
	"amplop/internal/util/sensitive"
)

// The settings a copy of the server has in every test, the keys unless its
// [CopyOptions.Settings] give others, so the "with users" template's saved
// secrets and links stay valid in every test.
const (
	// PublicURL is where members would open amplop: links in emails start
	// with it, and Google sends a browser back to it. Tests reach a copy at
	// [Copy.URL] instead.
	PublicURL      = "https://mail.example.com"
	encryptionKeys = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
)

// fixedSettings are the environment variables a copy's settings may not
// set: the kit sets them for every copy, for the reason
// [CopyOptions.Settings] gives.
var fixedSettings = []string{"AMPLOP_DATABASE_URL", "AMPLOP_DATABASE_PASSWORD", "AMPLOP_PUBLIC_URL"}

// deleteIndexesWait bounds the deletion of a test's search indexes, each
// of which takes Meilisearch milliseconds.
const deleteIndexesWait = 10 * time.Second

// googleClient is the OAuth client the kit registers in a test's Google
// emulator and gives every copy.
var googleClient = googleemulator.Client{ID: "amplop-test.apps.googleusercontent.com", Secret: "amplop-test-secret"}

// Options says how [NewDeployment] sets a deployment up. The zero value
// takes the "with users" template, without Gmail.
type Options struct {
	// Empty starts from a migrated database with no accounts, e.g. for a
	// test of the first administrator's setup, instead of the "with users"
	// template. [Deployment.Admin] and [Deployment.Member] then fail the
	// test.
	Empty bool
	// Version, if set, starts from a database of an older release, with no
	// accounts: its newest migration is this one, e.g. 8, so a copy updates
	// it at its start.
	Version int64
	// Gmail, if set, starts a Google emulator with this seed, with the
	// kit's OAuth client added, and points every copy's Google settings at
	// it; [Deployment.Gmail] is the emulator.
	Gmail *googleemulator.Seed
}

// Deployment is what the copies of amplop in one test share: a database, a
// clock, a search index prefix, a content folder, and Gmail on request. It
// runs no process: a test starts each copy of the server with
// [Deployment.StartCopy].
type Deployment struct {
	// Client sends requests as the web app does (see [NewClient]),
	// signed in as no one.
	Client *http.Client
	// Clock is the clock every copy counts by, and dates what it saves and
	// sends by. It starts at amplop's clock at the program's start, in UTC,
	// with a fixed fraction of a second, and moves only when the test moves
	// it.
	//
	// Rows made while it stands still share one time, and sessions and
	// outgoing messages list rows of one time in the order of their random
	// IDs: a test that checks an order moves the clock between the rows it
	// makes.
	//
	// Moving it leaves these times real:
	//   - The emulator's ID tokens expire an hour after it issues them, by
	//     real time, and amplop checks them by the clock: connect Gmail
	//     before moving the clock more than an hour.
	//   - A Retry-After date from Gmail is a real time: a moved clock
	//     shortens the wait it asks for, to none once past it.
	//   - DBOS fires schedules and ends durable sleeps by real time: a test
	//     fires a schedule itself, and a sleep holds
	//     [Deployment.WaitForJobs] for its real length.
	//   - DBOS dates its runs by real time, and amplop reads them by it: a
	//     moved clock neither makes syncing look stopped nor ages runs
	//     toward deletion.
	//   - Log lines carry real times.
	Clock *clockwork.FakeClock
	// DB is a pool on the test's database, for checks of what was saved.
	// It reaches PostgreSQL directly, so a copy's crash does not cut it.
	DB *pgxpool.Pool
	// Gmail is the test's Google emulator, nil without [Options.Gmail].
	Gmail *googleemulator.Emulator

	t             testing.TB
	empty         bool
	dbURL         string
	indexPrefix   string
	contentFolder string
	logs          *gatedio.ByteBuffer

	// mu guards the bookkeeping below, which copies and checks running on
	// other goroutines change.
	mu       sync.Mutex
	copies   []*Copy         // copies launched so far, in their order
	accepted map[string]bool // failed job runs already reported or expected

	jobsOnce   sync.Once
	jobsClient *dbosutil.Client
	jobsErr    error
}

// NewDeployment sets up a deployment for the test: a database of its own,
// a clock, a search index prefix and a content folder of its own, and Gmail
// if options ask for it. It runs no copy of the server. It fails the test if
// any of these cannot be set up. When the test ends, after every copy has
// stopped, it fails the test for each job run that ended in error and
// that no [Deployment.WaitForJobs] reported, and for each log line that
// holds an email address, and deletes the search indexes under the prefix.
func NewDeployment(t testing.TB, options Options) *Deployment {
	t.Helper()

	// 1. Take a database: a copy of a template. Its drop is the first
	// cleanup, so it runs last, once nothing below uses the database.
	var dbURL string
	switch {
	case options.Version != 0:
		dbURL = postgrestest.MigratedTo(t, options.Version)
	case options.Empty:
		dbURL = postgrestest.Migrated(t)
	default:
		users, err := withUsers()
		require.NoError(t, err, "make the \"with users\" template")
		dbURL = users.template.Copy(t)
	}

	// 2. Start Gmail, and make the content folder and the search index
	// prefix. The folder, and the indexes under the prefix, are deleted
	// after every copy, which stops in a later cleanup.
	d := &Deployment{
		t:             t,
		empty:         options.Empty || options.Version != 0,
		dbURL:         dbURL,
		Clock:         clockwork.NewFakeClockAt(programTime()),
		logs:          gatedio.NewByteBuffer(),
		accepted:      map[string]bool{},
		contentFolder: t.TempDir(),
	}
	if options.Gmail != nil {
		seed := *options.Gmail
		client := googleClient
		client.RedirectURIs = []string{mailapi.GoogleCallbackURL(mustParse(PublicURL))}
		seed.Clients = append([]googleemulator.Client{client}, seed.Clients...)
		d.Gmail = googleemulator.Start(t, seed)
	}
	prefix, deleteIndexes, err := newIndexPrefix()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, deleteIndexes()) })
	d.indexPrefix = prefix
	d.DB, err = pgxpool.New(t.Context(), dbURL)
	require.NoError(t, err)
	t.Cleanup(d.DB.Close)
	// 3. Report the job runs that failed, once every copy, which a later
	// cleanup stops, has stopped.
	t.Cleanup(d.closeJobs)
	// 4. Report each line that holds an email address, at the same time.
	t.Cleanup(func() {
		assert.Empty(t, linesWithAddress(d.Logs()), "the log holds an \"@\", which may be an email address; backend/README.md, \"Logs and request IDs\", says what a line may hold")
	})
	d.Client = NewClient(t)
	return d
}

// Logs returns what every copy of the deployment has logged so far, in
// amplop's text format, one line per record.
func (d *Deployment) Logs() string {
	return d.logs.String()
}

// linesWithAddress returns each line of logs that holds an email address,
// as it is or encoded for a URL. It passes the two other texts that hold
// an "@": the mail server's user name, which an administrator saved, on the
// line of a failed send, and the database's URL, which DBOS logs without its
// password, in a field of its own or inside an error.
func linesWithAddress(logs string) []string {
	var found []string
	for line := range strings.Lines(logs) {
		failedSend := strings.Contains(line, ` msg="system email send failed" `)
		for word := range strings.FieldsSeq(line) {
			if failedSend && strings.HasPrefix(word, "username=") || strings.Contains(word, "postgres://") {
				continue
			}
			if strings.Contains(word, "@") || strings.Contains(word, "%40") {
				found = append(found, line)
				break
			}
		}
	}
	return found
}

// newIndexPrefix makes a search index prefix no other test uses, in the
// program's Meilisearch. It returns the prefix with a function that deletes
// the indexes under it, or an error if Meilisearch did not start.
func newIndexPrefix() (prefix string, deleteIndexes func() error, err error) {
	systems, err := startedOutside()
	if err != nil {
		return "", nil, err
	}
	// Meilisearch lists a worker's indexes by prefix, so no prefix may
	// start another: each is as long as every other and ends in "_".
	prefix = "t" + newName() + "_"
	deleteIndexes = func() error {
		index := meilisearch.New(meilisearch.Settings{URL: systems.searchURL, Key: sensitive.NewText(systems.searchKey), IndexPrefix: prefix})
		defer index.Close()
		// Each deletion waits for Meilisearch's task; a stuck one would
		// hold the test's end without a word.
		ctx, cancel := context.WithTimeout(context.Background(), deleteIndexesWait)
		defer cancel()
		owners, err := index.Owners(ctx)
		if err != nil {
			return fmt.Errorf("list the search indexes under its prefix: %w", err)
		}
		var errs []error
		for _, owner := range owners {
			if err := index.DeleteOwner(ctx, owner); err != nil {
				errs = append(errs, fmt.Errorf("delete the test's search index of member %d: %w", owner, err))
			}
		}
		return errors.Join(errs...)
	}
	return prefix, deleteIndexes, nil
}

// copyConfig returns the settings of a copy on the database at dbURL, with
// Gmail at gmail if not nil, the search index prefix and the content folder
// given, and settings over the kit's, as [config.Parse] reads them. It
// returns an error if the settings are refused.
func copyConfig(dbURL string, gmail *googleemulator.Emulator, prefix, contentFolder string, settings map[string]string) (config.Config, error) {
	systems, err := startedOutside()
	if err != nil {
		return config.Config{}, err
	}
	env := map[string]string{
		"AMPLOP_DATABASE_URL":      postgrestest.Address(dbURL),
		"AMPLOP_DATABASE_PASSWORD": postgrestest.Password(),
		"AMPLOP_PUBLIC_URL":        PublicURL,
		"AMPLOP_ENCRYPTION_KEYS":   encryptionKeys,
		"AMPLOP_MEILISEARCH_URL":   systems.searchURL,
		"AMPLOP_MEILISEARCH_KEY":   systems.searchKey,
		"AMPLOP_CONTENT_FOLDER":    contentFolder,
	}
	if gmail != nil {
		env["AMPLOP_GOOGLE_CLIENT_ID"] = googleClient.ID
		env["AMPLOP_GOOGLE_CLIENT_SECRET"] = googleClient.Secret
		env["AMPLOP_GOOGLE_BASE_URL"] = gmail.BaseURL.String()
	}
	maps.Copy(env, settings)
	cfg, err := config.Parse(func(name string) string { return env[name] })
	if err != nil {
		return config.Config{}, err
	}
	// No variable sets it.
	cfg.Search.IndexPrefix = prefix
	return cfg, nil
}

// startedOutside returns the program's Meilisearch, or an error if it did
// not start or [Main] did not run.
func startedOutside() (outsideSystems, error) {
	if outside == nil {
		return outsideSystems{}, errors.New("servertest: call servertest.Main from the package's TestMain")
	}
	return outside()
}

// mustParse returns raw parsed, a URL this package writes itself.
func mustParse(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil {
		panic(err)
	}
	return u
}

// jobs returns the DBOS client the kit reads the test's jobs through,
// opened on first use and closed when the test ends ([Deployment.closeJobs]).
func (d *Deployment) jobs() (dbos.Client, error) {
	d.jobsOnce.Do(func() {
		d.jobsClient, d.jobsErr = newJobsClient(d.dbURL)
	})
	if d.jobsErr != nil {
		return nil, d.jobsErr
	}
	return d.jobsClient.DBOS(), nil
}

// newJobsClient opens a DBOS client of amplop's work on the database at
// dbURL, logging nothing.
func newJobsClient(dbURL string) (*dbosutil.Client, error) {
	return dbosutil.NewClient(context.Background(), databaseSettings(dbURL), "amplop test jobs", slog.New(slog.DiscardHandler))
}

// databaseSettings returns the kit's database at dbURL as amplop's
// settings, its password apart from the address.
func databaseSettings(dbURL string) postgres.Settings {
	return postgres.Settings{URL: postgrestest.Address(dbURL), Password: sensitive.NewText(postgrestest.Password())}
}
