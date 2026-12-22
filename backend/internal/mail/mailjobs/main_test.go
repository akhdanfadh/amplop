package mailjobs

import (
	"context"
	"errors"
	"log/slog"
	neturl "net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailstore"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/messagecontent/s3"
	"amplop/internal/mail/outgoingmessage"
	"amplop/internal/mail/provider/google"
	"amplop/internal/util/encryption"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

var discard = slog.New(slog.DiscardHandler)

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

// newWorker opens a worker on url as the executor id with the kit's
// settings, registers the jobs of services on it, waiting and retrying as
// waits says, and returns it.
func newWorker(url, id string, services Services, waits Waits, logger *slog.Logger) (*dbosutil.Worker, error) {
	worker, err := dbosutil.NewWorker(databaseSettings(url), "amplop test", id, dbosutil.DefaultSettings(), logger)
	if err != nil {
		return nil, err
	}
	if err := Register(worker, services, waits, logger); err != nil {
		return nil, errors.Join(err, worker.Shutdown())
	}
	return worker, nil
}

// gmailAccounts returns connected accounts with a Google client that has
// made-up credentials, so a worker given them takes the Google queue's
// runs. The client is built only: nothing here calls it.
func gmailAccounts() *connectedaccount.Service {
	return connectedaccount.New(nil, nil, gmailClient(), microtime.Now)
}

// gmailClient returns a Google client with made-up credentials, for what is
// built only: a job that called it would reach the real Gmail.
func gmailClient() *google.Client {
	return google.New(google.Settings{ClientID: "test-client", ClientSecret: sensitive.NewText("test-secret")}, microtime.Now)
}

// accountStack is a [clientStack] with a member's connected account, whose
// connect saved its sync, and the services a worker's jobs call on it.
// Removals and sends reach Google through gmail, and syncs read Gmail
// through the connector [newAccountStack] was given.
type accountStack struct {
	db      *mailstore.DB
	conn    *pgx.Conn
	url     string
	member  int64
	account int64
	gmail   *scriptedGoogle
	// now is the clock the services count by.
	now      time.Time
	services Services
}

// newAccountStack returns an [accountStack] whose syncs read the account's
// mail with mail.
func newAccountStack(t *testing.T, mail mailsync.Connector) *accountStack {
	t.Helper()
	db, conn, url := clientStack(t)
	var member int64
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT id FROM users WHERE email = 'admin@example.com'").Scan(&member))
	ring, err := encryption.New("1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	require.NoError(t, err)
	account, err := connectAccount(t, db, ring, member,
		connectedaccount.Identity{Subject: "100000000000000000001", Email: "alex@example.com"}, "refresh-secret-1")
	require.NoError(t, err)

	s := &accountStack{db: db, conn: conn, url: url, member: member, account: account.ID, gmail: newScriptedGoogle(), now: microtime.Now().UTC()}
	clock := func() time.Time { return s.now }
	accounts := connectedaccount.New(db, ring, s.gmail, clock)
	syncs := mailsync.New(db, accounts, NewClient(nil), mail, clock, discard)
	// Built only: a worker with Gmail registers its jobs, which no test on
	// this stack runs.
	content := s3.New(s3.Settings{Endpoint: &neturl.URL{Scheme: "http", Host: "localhost"}})
	s.services = Services{
		Accounts:         accounts,
		OutgoingMessages: outgoingmessage.New(db, accounts, s.gmail, clock),
		Syncs:            syncs,
		MessageContent:   messagecontent.New(db, accounts, syncs, content, gmailClient(), clock, discard),
	}
	return s
}

// worker launches a worker that runs jobs with the stack's services, its
// schedules paused, waiting and retrying as waits says, and shuts it down
// when the test ends.
func (s *accountStack) worker(t *testing.T, waits Waits) *dbosutil.Worker {
	t.Helper()
	settings := dbosutil.DefaultSettings()
	// A sync firing on the minute would be a second run of the account, and
	// ask the scripted Google for more than it answers.
	settings.PauseSchedules = true
	worker, err := dbosutil.NewWorker(databaseSettings(s.url), "amplop test", "worker", settings, discard)
	require.NoError(t, err)
	require.NoError(t, Register(worker, s.services, waits, discard))
	require.NoError(t, worker.Launch())
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })
	return worker
}

// syncedAccount is the account the tests' jobs work on.
const syncedAccount = 7

// wait bounds every wait for a workflow in these tests.
const wait = 10 * time.Second

// workflowStatus returns the status DBOS recorded for workflow id at url,
// e.g. PENDING.
func workflowStatus(t *testing.T, url, id string) string {
	t.Helper()

	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())

	var status string
	err = conn.QueryRow(t.Context(), "SELECT status FROM dbos.workflow_status WHERE workflow_uuid = $1", id).Scan(&status)
	require.NoError(t, err)
	return status
}

// quick returns policy with its waits shortened to a millisecond, keeping
// how many retries it has.
func quick(policy dbosutil.Retries) dbosutil.Retries {
	policy.Base, policy.Ceiling = time.Millisecond, time.Millisecond
	return policy
}
