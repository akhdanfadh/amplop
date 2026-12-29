package mailjobs

import (
	"context"
	"errors"
	"log/slog"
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
	"amplop/internal/mail/outgoingmessage"
	"amplop/internal/mail/provider/google"
	"amplop/internal/mail/search"
	"amplop/internal/util/encryption"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

var discard = slog.New(slog.DiscardHandler)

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

// services is what [Register] takes, so a test replaces what its jobs call
// and registers the rest as built.
type services struct {
	accounts         *connectedaccount.Service
	syncs            *mailsync.Service
	outgoingMessages *outgoingmessage.Service
	messageContent   *messagecontent.Service
	searches         *search.Service
	content          contentStore
}

// newServices returns the services [Register] takes on the database at url,
// built as package mail builds them, with gmail as their Google client,
// index as the search index, and no content store, as nothing here reads or
// saves content. They hold no keyring, so a job that takes an account's
// token needs accounts of its own, as [newAccountStack] builds. The content
// deletions delete from a [contentFolder] that holds nothing. It returns
// the kit's client too, which closes with the pool when the test ends.
func newServices(t *testing.T, url string, gmail *google.Client, index search.Index) (services, *dbosutil.Client) {
	t.Helper()
	kit, err := dbosutil.NewClient(t.Context(), databaseSettings(url), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, kit.Close()) })
	pool, err := postgres.Open(t.Context(), databaseSettings(url), "amplop test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	client := NewClient(kit)
	db := mailstore.New(pool, client)
	accounts := connectedaccount.New(db, nil, gmail, microtime.Now)
	syncs := mailsync.New(db, accounts, client, gmail, microtime.Now, discard)
	messageContent := messagecontent.New(db, accounts, syncs, nil, gmail, microtime.Now, discard)
	return services{
		accounts:         accounts,
		syncs:            syncs,
		outgoingMessages: outgoingmessage.New(db, accounts, gmail, microtime.Now),
		messageContent:   messageContent,
		searches:         search.New(db, messageContent, index),
		content:          newContentFolder(t),
	}, kit
}

// register adds the jobs of s to w, as package mail does.
func (s services) register(w *dbosutil.Worker, waits Waits, logger *slog.Logger) error {
	return Register(w, s.accounts, s.syncs, s.outgoingMessages, s.messageContent, s.searches, s.content, waits, logger)
}

// newWorker opens a worker on url as the executor id, its schedules paused
// so only a test fires one, registers the jobs of s on it, waiting and
// retrying as waits says, and returns it.
func newWorker(url, id string, s services, waits Waits, logger *slog.Logger) (*dbosutil.Worker, error) {
	settings := dbosutil.DefaultSettings()
	// A run firing by itself would race with the run a test fires, and ask
	// a scripted Google for more than it answers.
	settings.PauseSchedules = true
	worker, err := dbosutil.NewWorker(context.Background(), databaseSettings(url), "amplop test", id, settings, logger)
	if err != nil {
		return nil, err
	}
	if err := s.register(worker, waits, logger); err != nil {
		return nil, errors.Join(err, worker.Shutdown())
	}
	return worker, nil
}

// launchWorker launches a [newWorker] with s on url, waiting and retrying
// as waits says, and shuts it down when the test ends.
func launchWorker(t *testing.T, url string, s services, waits Waits) *dbosutil.Worker {
	t.Helper()
	worker, err := newWorker(url, "worker", s, waits, discard)
	require.NoError(t, err)
	require.NoError(t, worker.Launch())
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })
	return worker
}

// gmailClient returns a Google client with made-up credentials, for what is
// built only: a job that called it would reach the real Gmail. A worker
// whose services hold it takes the Google queues' runs.
func gmailClient() *google.Client {
	return google.New(google.Settings{ClientID: "test-client", ClientSecret: sensitive.NewText("test-secret")}, microtime.Now)
}

// noGmailClient returns the Google client of an amplop without Google
// settings, which does not offer Gmail.
func noGmailClient() *google.Client {
	return google.New(google.Settings{}, microtime.Now)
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
	services services
}

// newAccountStack returns an [accountStack] whose syncs read the account's
// mail with mail.
func newAccountStack(t *testing.T, mail mailsync.Connector) *accountStack {
	t.Helper()
	db, conn, url := clientStack(t)
	var member int64
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT id FROM users WHERE email = 'admin@example.com'").Scan(&member))
	ring, err := encryption.New("AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	require.NoError(t, err)
	account, err := connectAccount(t, db, ring, member,
		connectedaccount.Identity{Subject: "100000000000000000001", Email: "alex@example.com"}, "refresh-secret-1")
	require.NoError(t, err)

	built, kit := newServices(t, url, gmailClient(), &scriptedIndex{})
	s := &accountStack{db: db, conn: conn, url: url, member: member, account: account.ID, gmail: newScriptedGoogle(), now: microtime.Now().UTC(), services: built}
	clock := func() time.Time { return s.now }
	// What a removal, a send and a sync call. The rest stays as built: the
	// one other job that would reach Gmail, the body fetch, is started by its
	// schedule alone, which every test worker pauses.
	s.services.accounts = connectedaccount.New(db, ring, s.gmail, clock)
	s.services.outgoingMessages = outgoingmessage.New(db, s.services.accounts, s.gmail, clock)
	s.services.syncs = mailsync.New(db, s.services.accounts, NewClient(kit), mail, clock, discard)
	return s
}

// worker launches a worker that runs jobs with the stack's services, waiting
// and retrying as waits says, and shuts it down when the test ends.
func (s *accountStack) worker(t *testing.T, waits Waits) *dbosutil.Worker {
	t.Helper()
	return launchWorker(t, s.url, s.services, waits)
}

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

// keepCredential has a disconnect keep any account's token for the job that
// revokes it, as [connectedaccount.Service.Disconnect] does for one a key
// opens.
func keepCredential(connectedaccount.StoredAccount) bool { return true }
