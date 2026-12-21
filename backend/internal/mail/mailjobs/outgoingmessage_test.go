package mailjobs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailstore"
	"amplop/internal/mail/outgoingmessage"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// fakeSends answers each step as set and counts the calls. checkGate, when
// set, holds Check until it is closed or the step's context ends.
type fakeSends struct {
	prepared   outgoingmessage.Preparation
	prepareErr error
	sent       outgoingmessage.Status
	sendErr    error
	checked    outgoingmessage.Status
	checkErr   error
	gaveUp     outgoingmessage.Status
	// giveUpFails is how many GiveUp calls fail before one succeeds.
	giveUpFails int

	checkStarted chan struct{}
	checkGate    chan struct{}

	mu        sync.Mutex
	calls     map[string]int
	historyID string
}

func newFakeSends() *fakeSends {
	return &fakeSends{
		prepared: outgoingmessage.Preparation{Status: outgoingmessage.StatusWaiting, HistoryID: "1200"},
		sent:     outgoingmessage.StatusSent,
		checked:  outgoingmessage.StatusSent,
		gaveUp:   outgoingmessage.StatusFailed,
		calls:    map[string]int{},
	}
}

func (f *fakeSends) count(step string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[step]++
}

// called returns how many times step ran.
func (f *fakeSends) called(step string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[step]
}

func (f *fakeSends) PrepareSend(context.Context, uuid.UUID) (outgoingmessage.Preparation, error) {
	f.count("prepare")
	return f.prepared, f.prepareErr
}

func (f *fakeSends) SendPrepared(context.Context, uuid.UUID) (outgoingmessage.Status, error) {
	f.count("send")
	return f.sent, f.sendErr
}

func (f *fakeSends) CheckSent(ctx context.Context, _ uuid.UUID, historyID string) (outgoingmessage.Status, error) {
	f.count("check")
	f.mu.Lock()
	f.historyID = historyID
	f.mu.Unlock()
	if f.checkGate != nil {
		f.checkStarted <- struct{}{}
		select {
		case <-f.checkGate:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return f.checked, f.checkErr
}

func (f *fakeSends) GiveUpSend(context.Context, uuid.UUID) (outgoingmessage.Status, error) {
	f.count("give up")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls["give up"] <= f.giveUpFails {
		return "", errors.New("database unavailable")
	}
	return f.gaveUp, nil
}

// sendWorker launches a worker with id on url sending with sends, waiting
// and retrying as jobs says.
func sendWorker(t *testing.T, url, id string, sends outgoingMessages, jobs Waits) *dbosutil.Worker {
	t.Helper()
	worker, err := newWorker(url, id, Services{OutgoingMessages: sends}, jobs, discard)
	require.NoError(t, err)
	require.NoError(t, worker.Launch())
	return worker
}

// enqueueSend enqueues a send of a new message ID, as a client does, and
// returns its handle.
func enqueueSend(t *testing.T, worker *dbosutil.Worker) dbos.WorkflowHandle[outgoingmessage.Status] {
	t.Helper()
	id := uuid.New()
	handle, err := dbos.Enqueue[outgoingmessage.Status](worker.Context(), googleSendQueue, outgoingMessageWorkflow,
		OutgoingMessageInput{MessageID: id}, dbos.WithEnqueueWorkflowID(outgoingMessageWorkflowID(id)))
	require.NoError(t, err)
	return handle
}

func TestOutgoingMessage(t *testing.T) {
	sends := newFakeSends()
	worker := sendWorker(t, postgrestest.Migrated(t), "worker", sends, DefaultWaits())
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })

	status, err := enqueueSend(t, worker).GetResult(dbos.WithHandleTimeout(wait))

	require.NoError(t, err)
	assert.Equal(t, outgoingmessage.StatusSent, status)
	assert.Equal(t, 1, sends.called("send"))
	assert.Zero(t, sends.called("check"))
}

// A message that ended before sending, e.g. its sender changed, is not
// sent.
func TestOutgoingMessageEnded(t *testing.T) {
	sends := newFakeSends()
	sends.prepared = outgoingmessage.Preparation{Status: outgoingmessage.StatusFailed}
	worker := sendWorker(t, postgrestest.Migrated(t), "worker", sends, DefaultWaits())
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })

	status, err := enqueueSend(t, worker).GetResult(dbos.WithHandleTimeout(wait))

	require.NoError(t, err)
	assert.Equal(t, outgoingmessage.StatusFailed, status)
	assert.Zero(t, sends.called("send"))
}

// An unanswered send is checked from the position noted before it, after
// the delay, and never sent again.
func TestOutgoingMessageUnanswered(t *testing.T) {
	jobs := DefaultWaits()
	jobs.CheckDelay = time.Millisecond
	sends := newFakeSends()
	sends.sent = outgoingmessage.StatusSending
	worker := sendWorker(t, postgrestest.Migrated(t), "worker", sends, jobs)
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })

	status, err := enqueueSend(t, worker).GetResult(dbos.WithHandleTimeout(wait))

	require.NoError(t, err)
	assert.Equal(t, outgoingmessage.StatusSent, status)
	assert.Equal(t, 1, sends.called("send"))
	assert.Equal(t, 1, sends.called("check"))
	assert.Equal(t, "1200", sends.historyID)
}

// A worker stopped during the check leaves the send pending; the next
// worker with its ID resumes at the check, never sending again.
func TestOutgoingMessageResume(t *testing.T) {
	// Given a worker stopped while the check of an unanswered send runs.
	jobs := DefaultWaits()
	jobs.CheckDelay = time.Millisecond
	url := postgrestest.Migrated(t)
	sends := newFakeSends()
	sends.sent = outgoingmessage.StatusSending
	sends.checkStarted = make(chan struct{}, 2)
	sends.checkGate = make(chan struct{})
	first := sendWorker(t, url, "worker", sends, jobs)
	handle := enqueueSend(t, first)
	postgrestest.Receive(t, sends.checkStarted, "check started")
	require.NoError(t, first.Shutdown())
	assert.Equal(t, "PENDING", workflowStatus(t, url, handle.GetWorkflowID()))

	// When another worker with the same ID launches.
	close(sends.checkGate)
	second := sendWorker(t, url, "worker", sends, jobs)
	t.Cleanup(func() { assert.NoError(t, second.Shutdown()) })

	// Then the send ends from the check, sent once.
	resumed, err := dbos.RetrieveWorkflow[outgoingmessage.Status](second.Context(), handle.GetWorkflowID())
	require.NoError(t, err)
	status, err := resumed.GetResult(dbos.WithHandleTimeout(wait))
	require.NoError(t, err)
	assert.Equal(t, outgoingmessage.StatusSent, status)
	assert.Equal(t, 1, sends.called("prepare"))
	assert.Equal(t, 1, sends.called("send"))
	assert.Equal(t, 2, sends.called("check"))
}

// Sends are retried 5 more times, waiting 2, 4, 8, 16, then 30 seconds,
// and checks 3 more times, waiting 30 seconds, 1, then 2 minutes, after 2
// minutes; giving up that keeps failing waits 15 minutes between rounds, as
// the backend README promises.
func TestSendRetryPolicy(t *testing.T) {
	assert.Equal(t, dbosutil.Retries{Attempts: 5, Base: 2 * time.Second, Ceiling: 30 * time.Second}, DefaultWaits().SendRetries)
	assert.Equal(t, dbosutil.Retries{Attempts: 3, Base: 30 * time.Second, Ceiling: 2 * time.Minute}, DefaultWaits().CheckRetries)
	assert.Equal(t, 2*time.Minute, DefaultWaits().CheckDelay)
	assert.Equal(t, 15*time.Minute, DefaultWaits().GiveUpDelay)
}

// scriptedGoogle stands in for Google, at the edge outgoing messages reach
// it by: its token endpoint, which hands out one access token, and Gmail's
// mailbox read, send, and check, which answer as the test sets. It counts
// each Gmail call.
type scriptedGoogle struct {
	// mailboxErr, sendErr, and findErr, when set, are what every
	// Mailbox, Send, or FindSent call returns.
	mailboxErr error
	sendErr    error
	findErr    error
	// sent is what Send returns without sendErr.
	sent outgoingmessage.Sent
	// email is the address Mailbox names the account by.
	email string
	// onMailbox and onSend, when set, run at each Mailbox or Send call,
	// before it answers; onMailbox is given the call's count, from 1.
	onMailbox func(call int)
	onSend    func()

	mu    sync.Mutex
	calls map[string]int
}

func newScriptedGoogle() *scriptedGoogle {
	return &scriptedGoogle{
		sent:  outgoingmessage.Sent{ProviderMessageID: "gmail-1", ProviderThreadID: "thread-1"},
		email: "alex@example.com",
		calls: map[string]int{},
	}
}

func (g *scriptedGoogle) count(call string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls[call]++
}

// called returns how many times call ran, e.g. "send".
func (g *scriptedGoogle) called(call string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[call]
}

func (*scriptedGoogle) Configured() bool { return true }

func (*scriptedGoogle) AuthCodeURL(_, _ sensitive.Text) string { return "" }

func (*scriptedGoogle) Exchange(context.Context, sensitive.Text, sensitive.Text) (connectedaccount.Grant, error) {
	return connectedaccount.Grant{}, errors.New("no consent in these tests")
}

func (*scriptedGoogle) Profile(context.Context, connectedaccount.AccessToken) (connectedaccount.Profile, error) {
	return connectedaccount.Profile{}, errors.New("no consent in these tests")
}

func (*scriptedGoogle) Refresh(context.Context, sensitive.Text) (connectedaccount.Renewal, error) {
	return connectedaccount.Renewal{AccessToken: connectedaccount.NewAccessToken("access-1"), Expiry: microtime.Now().Add(time.Hour)}, nil
}

func (*scriptedGoogle) Revoke(context.Context, sensitive.Text) error { return nil }

func (g *scriptedGoogle) Mailbox(context.Context, connectedaccount.AccessToken) (outgoingmessage.Mailbox, error) {
	g.count("mailbox")
	if g.onMailbox != nil {
		g.onMailbox(g.called("mailbox"))
	}
	if g.mailboxErr != nil {
		return outgoingmessage.Mailbox{}, g.mailboxErr
	}
	return outgoingmessage.Mailbox{Email: g.email, HistoryID: "1200"}, nil
}

func (g *scriptedGoogle) Send(context.Context, connectedaccount.AccessToken, []byte, string) (outgoingmessage.Sent, error) {
	g.count("send")
	if g.onSend != nil {
		g.onSend()
	}
	if g.sendErr != nil {
		return outgoingmessage.Sent{}, g.sendErr
	}
	return g.sent, nil
}

func (g *scriptedGoogle) FindSent(context.Context, connectedaccount.AccessToken, string, string) (outgoingmessage.Sent, error) {
	g.count("find")
	if g.findErr != nil {
		return outgoingmessage.Sent{}, g.findErr
	}
	return g.sent, nil
}

// sendStack is a database with a member's connected account, saving
// workflows with a [Client], and the outgoing message services on it,
// which reach Google through gmail.
type sendStack struct {
	conn    *pgx.Conn
	url     string
	member  int64
	account int64
	gmail   *scriptedGoogle
	// now is the clock the services count by.
	now      time.Time
	messages *outgoingmessage.Service
	sending  *outgoingmessage.Sending
}

func newSendStack(t *testing.T) *sendStack {
	t.Helper()
	db, conn, url := clientStack(t)
	var member int64
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT id FROM users WHERE email = 'admin@example.com'").Scan(&member))
	ring, err := encryption.New("1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	require.NoError(t, err)
	account, err := connectAccount(t, db, ring, member,
		connectedaccount.Identity{Subject: "100000000000000000001", Email: "alex@example.com"}, "refresh-secret-1")
	require.NoError(t, err)

	s := &sendStack{conn: conn, url: url, member: member, account: account.ID, gmail: newScriptedGoogle(), now: microtime.Now().UTC()}
	clock := func() time.Time { return s.now }
	accounts := connectedaccount.New(db, ring, s.gmail, clock)
	s.messages = outgoingmessage.NewService(db, accounts, clock)
	s.sending = outgoingmessage.NewSending(db, accounts, s.gmail, clock)
	return s
}

// worker launches a worker that sends with the stack's services, waiting
// and retrying as waits says, and shuts it down when the test ends.
func (s *sendStack) worker(t *testing.T, waits Waits) *dbosutil.Worker {
	t.Helper()
	worker := sendWorker(t, s.url, "worker", s.sending, waits)
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })
	return worker
}

// send saves a message from the member's account, which saves its send
// job, and returns the message's ID.
func (s *sendStack) send(t *testing.T) uuid.UUID {
	t.Helper()
	message, err := s.messages.Create(t.Context(), memberid.From(s.member), outgoingmessage.Draft{
		ConnectedAccountID: s.account,
		IdempotencyKey:     uuid.New(),
		Content:            outgoingmessage.Content{To: []string{"blair@example.com"}, Subject: "Lunch", Body: "Friday?"},
	})
	require.NoError(t, err)
	return message.ID
}

// result waits for the send of message id on worker to end and returns
// the status it ended with and its error.
func (s *sendStack) result(t *testing.T, worker *dbosutil.Worker, id uuid.UUID) (outgoingmessage.Status, error) {
	t.Helper()
	handle, err := dbos.RetrieveWorkflow[outgoingmessage.Status](worker.Context(), outgoingMessageWorkflowID(id))
	require.NoError(t, err)
	return handle.GetResult(dbos.WithHandleTimeout(wait))
}

// saved returns the status and failure saved for message id, the failure
// empty for none.
func (s *sendStack) saved(t *testing.T, id uuid.UUID) (outgoingmessage.Status, outgoingmessage.Failure) {
	t.Helper()
	var status, failure string
	require.NoError(t, s.conn.QueryRow(t.Context(),
		"SELECT status, coalesce(failure, '') FROM outgoing_messages WHERE id = $1", id).Scan(&status, &failure))
	return outgoingmessage.Status(status), outgoingmessage.Failure(failure)
}

// stepRuns returns the name of each step the send of message id
// recorded, in order, and whether it ended in an error.
func (s *sendStack) stepRuns(t *testing.T, id uuid.UUID) []stepRun {
	t.Helper()
	rows, err := s.conn.Query(t.Context(), `SELECT function_name, error IS NOT NULL FROM dbos.operation_outputs
		WHERE workflow_uuid = $1 ORDER BY function_id`, outgoingMessageWorkflowID(id))
	require.NoError(t, err)
	runs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[stepRun])
	require.NoError(t, err)
	return runs
}

// stepRun is one step a run recorded.
type stepRun struct {
	Name   string
	Failed bool
}

// An answered send saves Gmail's IDs for the message and the clock's time
// as when it was sent, since Gmail's answer to a send has no time. Gmail
// spells the account's address in other letter case here, which is still
// the account's own, as emailaddress.Parse reads both, so the message is
// sent once.
func TestOutgoingMessageSent(t *testing.T) {
	s := newSendStack(t)
	s.gmail.email = "Alex@Example.COM"
	worker := s.worker(t, DefaultWaits())

	id := s.send(t)
	status, err := s.result(t, worker, id)

	require.NoError(t, err)
	assert.Equal(t, outgoingmessage.StatusSent, status)
	assert.Equal(t, 1, s.gmail.called("send"))
	var providerID, threadID string
	var sentAt time.Time
	require.NoError(t, s.conn.QueryRow(t.Context(),
		"SELECT provider_message_id, provider_thread_id, sent_at FROM outgoing_messages WHERE id = $1", id).Scan(&providerID, &threadID, &sentAt))
	assert.Equal(t, "gmail-1", providerID)
	assert.Equal(t, "thread-1", threadID)
	assert.True(t, s.now.Equal(sentAt), "the clock's time, %s, not %s", s.now, sentAt)
}

// A step that keeps failing is retried with its policy, then the message
// is given up: failed when it waits, unknown when it may have been sent.
func TestOutgoingMessageGivesUp(t *testing.T) {
	cases := []struct {
		name string
		set  func(*scriptedGoogle)
		// call is the Gmail call that keeps failing, and runs how often
		// it runs: the first try and the policy's retries.
		call string
		runs int
		want outgoingmessage.Status
	}{
		{"prepare", func(g *scriptedGoogle) { g.mailboxErr = errors.New("google unavailable") }, "mailbox", 6, outgoingmessage.StatusFailed},
		{"send", func(g *scriptedGoogle) { g.sendErr = fmt.Errorf("%w: rate limited", outgoingmessage.ErrNotSent) }, "send", 6, outgoingmessage.StatusFailed},
		{"check", func(g *scriptedGoogle) {
			g.sendErr = outgoingmessage.ErrUnanswered
			g.findErr = errors.New("google unavailable")
		}, "find", 4, outgoingmessage.StatusUnknown},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			waits := DefaultWaits()
			waits.SendRetries = quick(waits.SendRetries)
			waits.CheckRetries = quick(waits.CheckRetries)
			waits.CheckDelay = time.Millisecond
			s := newSendStack(t)
			c.set(s.gmail)
			worker := s.worker(t, waits)

			id := s.send(t)
			status, err := s.result(t, worker, id)

			require.NoError(t, err)
			assert.Equal(t, c.want, status)
			saved, failure := s.saved(t, id)
			assert.Equal(t, c.want, saved)
			if c.want == outgoingmessage.StatusFailed {
				assert.Equal(t, outgoingmessage.FailureGaveUp, failure)
			}
			assert.Equal(t, c.runs, s.gmail.called(c.call))
			assert.Equal(t, 1, countSteps(s.stepRuns(t, id), giveUpStep), "one give up")
		})
	}
}

// countSteps returns how many of runs are of the step name.
func countSteps(runs []stepRun, name string) int {
	count := 0
	for _, run := range runs {
		if run.Name == name {
			count++
		}
	}
	return count
}

// A give up that cannot save, e.g. with the database down, is tried again
// after its wait until it is saved, so the message never stays waiting.
func TestOutgoingMessageGiveUpFails(t *testing.T) {
	// Given a message whose first step keeps failing, and a database that
	// refuses its give up's write twice: more than the one round of a try
	// and a retry the waits give a step. A sequence counts the refusals,
	// since the refusal's error rolls back what a table would count
	// (https://www.postgresql.org/docs/current/functions-sequence.html).
	waits := DefaultWaits()
	waits.SendRetries = dbosutil.Retries{Attempts: 1, Base: time.Millisecond, Ceiling: time.Millisecond}
	waits.GiveUpDelay = time.Millisecond
	s := newSendStack(t)
	s.gmail.mailboxErr = errors.New("google unavailable")
	_, err := s.conn.Exec(t.Context(), `CREATE SEQUENCE give_up_refusals;
		CREATE FUNCTION refuse_give_up() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				IF nextval('give_up_refusals') <= 2 THEN RAISE EXCEPTION 'give up refused'; END IF;
				RETURN NEW;
			END $$;
		CREATE TRIGGER refuse_give_up BEFORE UPDATE ON outgoing_messages
			FOR EACH ROW WHEN (NEW.failure = 'gave-up') EXECUTE FUNCTION refuse_give_up();`)
	require.NoError(t, err)
	worker := s.worker(t, waits)

	// When the member sends a message.
	id := s.send(t)
	status, err := s.result(t, worker, id)

	// Then the message ends given up, after a failed give up and a wait.
	require.NoError(t, err)
	assert.Equal(t, outgoingmessage.StatusFailed, status)
	saved, failure := s.saved(t, id)
	assert.Equal(t, outgoingmessage.StatusFailed, saved)
	assert.Equal(t, outgoingmessage.FailureGaveUp, failure)
	var giveUps []bool
	for _, run := range s.stepRuns(t, id) {
		if run.Name == giveUpStep {
			giveUps = append(giveUps, run.Failed)
		}
	}
	assert.Equal(t, []bool{true, false}, giveUps, "a give up that failed, then one that saved")
}

// A check whose account stopped meanwhile, e.g. Google refused its token,
// ends the message unknown, not failed: the send may have reached Gmail.
func TestOutgoingMessageCheckStopped(t *testing.T) {
	waits := DefaultWaits()
	waits.CheckDelay = time.Millisecond
	s := newSendStack(t)
	s.gmail.sendErr = outgoingmessage.ErrUnanswered
	s.gmail.onSend = func() {
		// The test's goroutine waits on the run, so a failure here is
		// reported by the check below.
		_, err := s.conn.Exec(context.Background(), "UPDATE connected_accounts SET needs_reconnect_since = now() WHERE id = $1", s.account)
		assert.NoError(t, err)
	}
	worker := s.worker(t, waits)

	id := s.send(t)
	status, err := s.result(t, worker, id)

	require.NoError(t, err)
	assert.Equal(t, outgoingmessage.StatusUnknown, status)
	saved, failure := s.saved(t, id)
	assert.Equal(t, outgoingmessage.StatusUnknown, saved)
	assert.Empty(t, failure)
	assert.Zero(t, s.gmail.called("find"), "no token, so no look in Sent")
}

// The send step reads the account and its member again: one that stopped
// after the first step ends the message failed with the reason, and a
// member deactivated after the step took its token stops it as it marks
// the message sending. Neither sends.
func TestOutgoingMessageSendStopped(t *testing.T) {
	cases := []struct {
		name string
		// call is the Mailbox call that stops the account: the first
		// step's, or the send step's, after its token.
		call    int
		stop    string
		failure outgoingmessage.Failure
	}{
		{"needs a reconnect", 1, "UPDATE connected_accounts SET needs_reconnect_since = now()", outgoingmessage.FailureNeedsReconnect},
		{"deactivated meanwhile", 2, "UPDATE users SET deactivated_at = now()", outgoingmessage.FailureDeactivated},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSendStack(t)
			s.gmail.onMailbox = func(call int) {
				if call != c.call {
					return
				}
				// The test's goroutine waits on the run, so a failure here
				// is reported by the checks below.
				_, err := s.conn.Exec(context.Background(), c.stop)
				assert.NoError(t, err)
			}
			worker := s.worker(t, DefaultWaits())

			id := s.send(t)
			status, err := s.result(t, worker, id)

			require.NoError(t, err)
			assert.Equal(t, outgoingmessage.StatusFailed, status)
			_, failure := s.saved(t, id)
			assert.Equal(t, c.failure, failure)
			assert.Zero(t, s.gmail.called("send"))
		})
	}
}

// rejectAtCommit makes every write of the kind event to table fail as its
// transaction commits, after the transaction's last statement, the
// workflow's save among them: a constraint trigger made DEFERRABLE
// INITIALLY DEFERRED fires at the end of the transaction
// (https://www.postgresql.org/docs/current/sql-createtrigger.html).
func rejectAtCommit(t *testing.T, conn *pgx.Conn, event, table string) {
	t.Helper()
	_, err := conn.Exec(t.Context(), `CREATE FUNCTION reject_write() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'write rejected'; END $$`)
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), "CREATE CONSTRAINT TRIGGER reject_write AFTER "+event+" ON "+table+" DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_write()")
	require.NoError(t, err)
}

// countSends returns how many send workflows are saved.
func countSends(t *testing.T, conn *pgx.Conn) int {
	t.Helper()
	var sends int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM dbos.workflow_status WHERE name = $1", outgoingMessageWorkflow).Scan(&sends))
	return sends
}

// clientAttempt returns member's attempt to send now.
func clientAttempt(member int64) outgoingmessage.Attempt {
	now := microtime.Now().UTC()
	return outgoingmessage.Attempt{MemberID: memberid.From(member), At: now, Since: now.Add(-24 * time.Hour)}
}

// clientMessage returns a message from sender, as build returns one.
func clientMessage(sender string) outgoingmessage.NewMessage {
	return outgoingmessage.NewMessage{
		From:            sender,
		Content:         outgoingmessage.Content{To: []string{"blair@example.com"}, Cc: []string{}, Bcc: []string{}, Subject: "Lunch", Body: "Friday?"},
		AmplopMessageID: "<" + uuid.New().String() + "@example.com>",
		CreatedAt:       microtime.Now().UTC(),
	}
}

// clientSend saves a message from member's account accountID through db,
// with a new key, and returns it or storage's error.
func clientSend(t *testing.T, db *mailstore.DB, member, accountID int64) (outgoingmessage.Message, error) {
	t.Helper()
	request := outgoingmessage.Request{AccountID: accountID, Key: uuid.New()}
	return db.InsertOutgoingMessage(t.Context(), clientAttempt(member), request, func(state outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
		return clientMessage(state.Sender.Email), nil
	})
}

// clientMember returns admin@example.com's ID and their connected account's,
// saved through db.
func clientMember(t *testing.T, db *mailstore.DB, conn *pgx.Conn) (int64, int64) {
	t.Helper()
	var member int64
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT id FROM users WHERE email = 'admin@example.com'").Scan(&member))
	ring, err := encryption.New("1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	require.NoError(t, err)
	account, err := connectAccount(t, db, ring, member,
		connectedaccount.Identity{Subject: "100000000000000000001", Email: "alex@example.com"}, "refresh-secret-1")
	require.NoError(t, err)
	return member, account.ID
}

// A save that fails as it commits, after every write of the message, its
// attempt, its key and its job, leaves neither the message nor its job.
func TestClientOutgoingRollback(t *testing.T) {
	// Given a member's account, and keys that fail as they commit.
	db, conn, _ := clientStack(t)
	member, account := clientMember(t, db, conn)
	rejectAtCommit(t, conn, "INSERT", "outgoing_message_keys")

	// When the member sends a message.
	_, err := clientSend(t, db, member, account)

	// Then it fails, and neither the message nor a send is saved.
	require.ErrorContains(t, err, "write rejected")
	var messages int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM outgoing_messages").Scan(&messages))
	assert.Zero(t, messages)
	assert.Zero(t, countSends(t, conn))
}

// A Send again that fails as it commits, after every write of the copy,
// its attempt, the original's link and its job, leaves neither the copy,
// the link nor the copy's job.
func TestClientOutgoingCopyRollback(t *testing.T) {
	// Given a failed message, and links to a copy that fail as they commit.
	db, conn, _ := clientStack(t)
	member, account := clientMember(t, db, conn)
	original, err := clientSend(t, db, member, account)
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), "UPDATE outgoing_messages SET status = 'failed', failure = 'gave-up' WHERE id = $1", original.ID)
	require.NoError(t, err)
	rejectAtCommit(t, conn, "UPDATE OF sent_again_as", "outgoing_messages")

	// When the member sends it again.
	_, err = db.InsertOutgoingMessageCopy(t.Context(), clientAttempt(member), original.ID, func(state outgoingmessage.CopyState) (outgoingmessage.NewMessage, error) {
		return clientMessage(state.Sender.Email), nil
	})

	// Then it fails, and only the original and its send are saved.
	require.ErrorContains(t, err, "write rejected")
	var messages int
	var sentAgainAs *uuid.UUID
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM outgoing_messages").Scan(&messages))
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT sent_again_as FROM outgoing_messages WHERE id = $1", original.ID).Scan(&sentAgainAs))
	assert.Equal(t, 1, messages)
	assert.Nil(t, sentAgainAs)
	assert.Equal(t, 1, countSends(t, conn), "the original's alone")
}

// Saving a message saves its send on the Google send queue, under the
// message's ID, with only that ID as input.
func TestClientOutgoingMessage(t *testing.T) {
	// Given a member with a connected account, through storage that saves
	// workflows with a Client.
	db, conn, _ := clientStack(t)
	member, account := clientMember(t, db, conn)

	// When the member sends a message.
	message, err := clientSend(t, db, member, account)
	require.NoError(t, err)

	// Then its send waits on the Google send queue, named for it, holding
	// neither content nor token.
	var id, input, queue string
	require.NoError(t, conn.QueryRow(t.Context(), `SELECT s.workflow_uuid, i.inputs, s.queue_name FROM dbos.workflow_input i
		JOIN dbos.workflow_status s USING (workflow_uuid) WHERE s.name = $1`, outgoingMessageWorkflow).Scan(&id, &input, &queue))
	assert.Equal(t, outgoingMessageWorkflowID(message.ID), id)
	assert.Equal(t, googleSendQueue, queue)
	decoded, err := base64.StdEncoding.DecodeString(input)
	require.NoError(t, err)
	assert.Contains(t, string(decoded), message.ID.String())
	assert.NotContains(t, string(decoded), "blair")
	assert.NotContains(t, string(decoded), "refresh")
}

// The names and shapes DBOS saves for a send outlive the code: a run an
// older release saved resumes on this one, which reads them back
// (https://docs.dbos.dev/golang/tutorials/upgrading-workflows). Each is
// compared with what a run saved before the send's rework; DBOS saves
// inputs and outputs as JSON unless given another serializer, which amplop
// is not (https://docs.dbos.dev/golang/reference/workflows-steps#serialization).
func TestOutgoingMessageSavedShapes(t *testing.T) {
	id := uuid.MustParse("bfd62c98-8013-4f82-b058-bb9a15f96d6d")
	encoded := func(value any) string {
		t.Helper()
		raw, err := json.Marshal(value)
		require.NoError(t, err)
		return string(raw)
	}

	assert.Equal(t, "amplop.outgoing-message", outgoingMessageWorkflow)
	assert.Equal(t, "amplop.google-send", googleSendQueue)
	assert.Equal(t, []string{"prepare send", "send message", "check sent", "give up"},
		[]string{prepareSendStep, sendMessageStep, checkSentStep, giveUpStep})
	assert.Equal(t, "amplop.outgoing-message/bfd62c98-8013-4f82-b058-bb9a15f96d6d", outgoingMessageWorkflowID(id))
	assert.JSONEq(t, `{"MessageID":"bfd62c98-8013-4f82-b058-bb9a15f96d6d"}`, encoded(OutgoingMessageInput{MessageID: id}))
	assert.JSONEq(t, `{"Status":"waiting","HistoryID":"1200"}`,
		encoded(outgoingmessage.Preparation{Status: outgoingmessage.StatusWaiting, HistoryID: "1200"}))
	assert.JSONEq(t, `"sending"`, encoded(outgoingmessage.StatusSending))
}
