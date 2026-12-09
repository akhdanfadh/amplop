package mailstore

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/outgoingmessage"
	"amplop/internal/util/microtime"
)

// fakeSendJobs saves each send job as a row of test_outgoing_message_jobs,
// in the caller's transaction, or returns err; account removals and full
// syncs go to [fakeAccountJobs].
type fakeSendJobs struct {
	fakeAccountJobs
	err error
}

func (w fakeSendJobs) EnqueueOutgoingMessage(ctx context.Context, tx pgx.Tx, messageID uuid.UUID) error {
	if w.err != nil {
		return w.err
	}
	_, err := tx.Exec(ctx, "INSERT INTO test_outgoing_message_jobs (message_id) VALUES ($1)", messageID)
	return err
}

// outgoingMessagesTest is a migrated database with two members, each with
// a connected account, and the outgoing message service on it.
type outgoingMessagesTest struct {
	connectedAccountsTest
	messages     *outgoingmessage.Service
	account      int64
	otherAccount int64
}

func newOutgoingMessagesTest(t *testing.T) outgoingMessagesTest {
	t.Helper()
	c := newConnectedAccountsTest(t)
	_, err := c.conn.Exec(t.Context(), "CREATE TABLE test_outgoing_message_jobs (message_id uuid NOT NULL)")
	require.NoError(t, err)
	c.db = New(c.db.pool, fakeSendJobs{})
	account, err := c.service.Connect(t.Context(), c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)
	other, err := c.service.Connect(t.Context(), c.otherMember, blairIdentity, "refresh-2")
	require.NoError(t, err)
	return outgoingMessagesTest{
		connectedAccountsTest: c,
		messages:              outgoingmessage.NewService(c.db, c.service, microtime.Now),
		account:               account.ID,
		otherAccount:          other.ID,
	}
}

// draft is a draft every rule accepts, from the member's account, with a
// new key.
func (o outgoingMessagesTest) draft() outgoingmessage.Draft {
	return outgoingmessage.Draft{
		ConnectedAccountID: o.account,
		IdempotencyKey:     uuid.New(),
		Content: outgoingmessage.Content{
			To:      []string{"Ann@example.com"},
			Cc:      []string{},
			Bcc:     []string{"cat@example.com", "dan@example.com"},
			Subject: "Lunch on Friday",
			Body:    "Are you free?",
		},
	}
}

// stored returns message as storage keeps it: without the account the
// service reads with it.
func stored(message outgoingmessage.Message) outgoingmessage.Message {
	message.Account = connectedaccount.Account{}
	return message
}

// countOutgoingMessages returns how many messages are saved for anyone.
func (o outgoingMessagesTest) countOutgoingMessages(t *testing.T) int64 {
	t.Helper()
	var count int64
	require.NoError(t, o.conn.QueryRow(t.Context(), "SELECT count(*) FROM outgoing_messages").Scan(&count))
	return count
}

func TestOutgoingMessageStorage(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	sentAt := time.Date(2031, 5, 6, 7, 8, 9, 0, time.UTC)
	messages := outgoingmessage.NewService(o.db, o.service, func() time.Time { return sentAt })

	created, err := messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)

	assert.Equal(t, o.account, created.ConnectedAccountID)
	assert.Equal(t, "alex@example.com", created.From)
	assert.Equal(t, o.draft().Content, created.Content)
	assert.Regexp(t, `^<[^<>@]+@example\.com>$`, created.AmplopMessageID)
	assert.Equal(t, outgoingmessage.StatusWaiting, created.Status)
	assert.Empty(t, created.Failure)
	assert.Empty(t, created.ProviderMessageID)
	assert.Nil(t, created.SentAt)
	assert.Equal(t, sentAt, created.CreatedAt.UTC())
	read, err := messages.Get(t.Context(), o.member, created.ID)
	require.NoError(t, err)
	assert.Equal(t, created, read)
}

func TestOutgoingMessageNotOwned(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	draft := o.draft()
	draft.ConnectedAccountID = o.otherAccount

	_, err := o.messages.Create(t.Context(), o.member, draft)

	require.ErrorIs(t, err, outgoingmessage.ErrAccountNotFound)
	assert.Equal(t, int64(0), o.countOutgoingMessages(t))
}

func TestOutgoingMessageNoAccount(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	draft := o.draft()
	draft.ConnectedAccountID = o.otherAccount + 100

	_, err := o.messages.Create(t.Context(), o.member, draft)

	require.ErrorIs(t, err, outgoingmessage.ErrAccountNotFound)
}

func TestOutgoingMessageStaleToken(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	_, err := o.conn.Exec(t.Context(), "UPDATE connected_accounts SET needs_reconnect_since = now() WHERE id = $1", o.account)
	require.NoError(t, err)

	_, err = o.messages.Create(t.Context(), o.member, o.draft())

	require.ErrorIs(t, err, outgoingmessage.ErrNeedsReconnect)
	assert.Equal(t, int64(0), o.countOutgoingMessages(t))
}

func TestOutgoingMessageBuildError(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	refused := errors.New("refused")

	_, err := o.db.InsertOutgoingMessage(t.Context(), o.attempt(), outgoingmessage.Request{AccountID: o.account, Key: uuid.New()}, func(outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
		return outgoingmessage.NewMessage{}, refused
	})

	require.ErrorIs(t, err, refused)
	assert.Equal(t, int64(0), o.countOutgoingMessages(t))
	assert.Equal(t, int64(0), o.countSendAttempts(t), "a refusal counts no attempt")
}

func TestOutgoingMessageSender(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	var got outgoingmessage.CreateState
	stop := errors.New("stop")

	_, err := o.db.InsertOutgoingMessage(t.Context(), o.attempt(), outgoingmessage.Request{AccountID: o.account, Key: uuid.New()}, func(state outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
		got = state
		return outgoingmessage.NewMessage{}, stop
	})

	require.ErrorIs(t, err, stop)
	assert.Equal(t, o.account, got.Sender.ConnectedAccountID)
	assert.Equal(t, "alex@example.com", got.Sender.Email)
	assert.False(t, got.Sender.NeedsReconnect)
	// The sealed token, which the service checks a key still opens.
	require.NoError(t, o.service.CheckToken(o.member, o.account, got.Sender.Credential))
	assert.Empty(t, got.Attempts)
}

func TestOutgoingMessageNotYours(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)

	_, err = o.messages.Get(t.Context(), o.otherMember, created.ID)

	require.ErrorIs(t, err, outgoingmessage.ErrNotFound)
}

func TestOutgoingMessageDisconnect(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)

	_, err = o.service.Disconnect(t.Context(), o.member, o.account)
	require.NoError(t, err)

	_, err = o.messages.Get(t.Context(), o.member, created.ID)
	require.ErrorIs(t, err, outgoingmessage.ErrNotFound)
	assert.Equal(t, int64(0), o.countOutgoingMessages(t))
}

// A reconnect that changes the account's email leaves a saved message's
// sender as it was.
func TestOutgoingMessageRenamed(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)
	renamed := connectedaccount.Identity{Subject: alexIdentity.Subject, Email: "alex.renamed@example.com"}

	_, err = o.service.Reconnect(t.Context(), o.member, o.account, renamed, "refresh-3")
	require.NoError(t, err)

	read, err := o.messages.Get(t.Context(), o.member, created.ID)
	require.NoError(t, err)
	assert.Equal(t, "alex@example.com", read.From)
}

// Only a sent message has a sent time and a Gmail ID, and it has both and a
// thread, which a reply has from when it is saved.
func TestOutgoingMessageSentState(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	cases := []struct {
		name, set, constraint string
	}{
		{"waiting with a sent time", "sent_at = now()", "outgoing_messages_sent_at"},
		{"waiting with a Gmail ID", "provider_message_id = 'gmail-1'", "outgoing_messages_provider_message_id"},
		{"sent without a Gmail ID", "status = 'sent', sent_at = now(), provider_thread_id = 'thread-1'", "outgoing_messages_provider_message_id"},
		{"sent without a thread ID", "status = 'sent', sent_at = now(), provider_message_id = 'gmail-1'", "outgoing_messages_provider_thread_id"},
		{"sent without a sent time", "status = 'sent', provider_message_id = 'gmail-1', provider_thread_id = 'thread-1'", "outgoing_messages_sent_at"},
		{"failed without a reason", "status = 'failed'", "outgoing_messages_failure"},
		{"waiting with a reason", "failure = 'refused'", "outgoing_messages_failure"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// A message of the case's own, so a case its rule stops
			// refusing changes no other case's row.
			created, err := o.messages.Create(t.Context(), o.member, o.draft())
			require.NoError(t, err)

			_, err = o.conn.Exec(t.Context(), "UPDATE outgoing_messages SET "+c.set+" WHERE id = $1", created.ID)

			assert.Equal(t, refusal{Constraint: c.constraint}, refusedBy(err))
		})
	}

	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)
	_, err = o.conn.Exec(t.Context(), `UPDATE outgoing_messages SET status = 'sent', sent_at = now(),
		provider_message_id = 'gmail-1', provider_thread_id = 'thread-1' WHERE id = $1`, created.ID)
	require.NoError(t, err)
}

// Recipients are kept as JMAP's EmailAddress, as synchronized mail keeps
// them.
func TestOutgoingMessageJSON(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)

	var to, cc, bcc string
	require.NoError(t, o.conn.QueryRow(t.Context(),
		"SELECT to_addresses::text, cc_addresses::text, bcc_addresses::text FROM outgoing_messages WHERE id = $1",
		created.ID).Scan(&to, &cc, &bcc))

	assert.JSONEq(t, `[{"name": "", "address": "Ann@example.com"}]`, to)
	assert.JSONEq(t, `[]`, cc)
	assert.JSONEq(t, `[{"name": "", "address": "cat@example.com"}, {"name": "", "address": "dan@example.com"}]`, bcc)
}

func TestOutgoingMessageNoSuchID(t *testing.T) {
	o := newOutgoingMessagesTest(t)

	_, err := o.messages.Get(t.Context(), o.member, uuid.New())

	require.ErrorIs(t, err, outgoingmessage.ErrNotFound)
}

// sendJobs lists the message IDs of the saved send jobs.
func (o outgoingMessagesTest) sendJobs(t *testing.T) []uuid.UUID {
	t.Helper()
	rows, err := o.conn.Query(t.Context(), "SELECT message_id FROM test_outgoing_message_jobs")
	require.NoError(t, err)
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	require.NoError(t, err)
	return ids
}

// Saving a message saves its send job with it.
func TestOutgoingMessageJob(t *testing.T) {
	o := newOutgoingMessagesTest(t)

	created, err := o.messages.Create(t.Context(), o.member, o.draft())

	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{created.ID}, o.sendJobs(t))
}

// A job that cannot be saved rolls the message back, so no message waits
// without one.
func TestOutgoingMessageJobFails(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	messages := outgoingmessage.NewService(New(o.db.pool, fakeSendJobs{err: errors.New("dbos down")}), o.service, microtime.Now)

	_, err := messages.Create(t.Context(), o.member, o.draft())

	require.ErrorContains(t, err, "dbos down")
	assert.Equal(t, int64(0), o.countOutgoingMessages(t))
}

// The job reads a message whoever owns it.
func TestOutgoingMessageToSend(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)

	read, err := o.db.ReadOutgoingMessageToSend(t.Context(), created.ID)
	require.NoError(t, err)
	assert.Equal(t, stored(created), read)

	_, err = o.db.ReadOutgoingMessageToSend(t.Context(), uuid.New())
	require.ErrorIs(t, err, outgoingmessage.ErrNotFound)
}

// A transition saves the state update decides, read under the row's lock.
func TestOutgoingMessageUpdate(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)
	sentAt := time.Date(2026, 11, 9, 10, 31, 0, 0, time.UTC)

	var seen outgoingmessage.Message
	saved, err := o.db.UpdateOutgoingMessage(t.Context(), created.ID, func(current outgoingmessage.SendState) (outgoingmessage.Transition, error) {
		seen = current.Message
		assert.False(t, current.SenderDeactivated)
		return outgoingmessage.Transition{
			Status: outgoingmessage.StatusSent,
			Sent:   outgoingmessage.Sent{ProviderMessageID: "gm-1", ProviderThreadID: "th-1"},
			SentAt: &sentAt,
		}, nil
	})

	require.NoError(t, err)
	assert.Equal(t, stored(created), seen)
	assert.Equal(t, outgoingmessage.StatusSent, saved.Status)
	assert.Equal(t, "gm-1", saved.ProviderMessageID)
	assert.Equal(t, "th-1", saved.ProviderThreadID)
	require.NotNil(t, saved.SentAt)
	assert.True(t, sentAt.Equal(*saved.SentAt))
	read, err := o.messages.Get(t.Context(), o.member, created.ID)
	require.NoError(t, err)
	assert.Equal(t, saved, stored(read))
}

// Each failure reason the service gives is one the table takes.
func TestOutgoingMessageFailures(t *testing.T) {
	failures := []outgoingmessage.Failure{
		outgoingmessage.FailureRefused, outgoingmessage.FailureSendingLimit,
		outgoingmessage.FailureNeedsReconnect, outgoingmessage.FailureTokenUnreadable,
		outgoingmessage.FailureDeactivated, outgoingmessage.FailureSenderChanged,
		outgoingmessage.FailureGaveUp,
	}
	o := newOutgoingMessagesTest(t)
	for _, failure := range failures {
		created, err := o.messages.Create(t.Context(), o.member, o.draft())
		require.NoError(t, err)

		saved, err := o.db.UpdateOutgoingMessage(t.Context(), created.ID, func(outgoingmessage.SendState) (outgoingmessage.Transition, error) {
			return outgoingmessage.Transition{Status: outgoingmessage.StatusFailed, Failure: failure}, nil
		})

		require.NoError(t, err, string(failure))
		assert.Equal(t, failure, saved.Failure)
	}
}

// A sender's new address is saved on the account; the message keeps the
// address it was saved with.
func TestOutgoingSenderEmail(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)

	saved, err := o.db.UpdateOutgoingMessage(t.Context(), created.ID, func(outgoingmessage.SendState) (outgoingmessage.Transition, error) {
		return outgoingmessage.Transition{
			Status:      outgoingmessage.StatusFailed,
			Failure:     outgoingmessage.FailureSenderChanged,
			SenderEmail: "alex.renamed@example.com",
		}, nil
	})

	require.NoError(t, err)
	assert.Equal(t, "alex@example.com", saved.From)
	accounts, err := o.service.List(t.Context(), o.member)
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	assert.Equal(t, "alex.renamed@example.com", accounts[0].Email)
}

// An error from update saves nothing.
func TestOutgoingUpdateError(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)
	refused := errors.New("refused")

	_, err = o.db.UpdateOutgoingMessage(t.Context(), created.ID, func(outgoingmessage.SendState) (outgoingmessage.Transition, error) {
		return outgoingmessage.Transition{}, refused
	})

	require.ErrorIs(t, err, refused)
	read, err := o.db.ReadOutgoingMessageToSend(t.Context(), created.ID)
	require.NoError(t, err)
	assert.Equal(t, stored(created), read)
}

// A message that went, e.g. with its account, cannot change.
func TestOutgoingMessageUpdateGone(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	called := false

	_, err := o.db.UpdateOutgoingMessage(t.Context(), uuid.New(), func(outgoingmessage.SendState) (outgoingmessage.Transition, error) {
		called = true
		return outgoingmessage.Transition{}, nil
	})

	require.ErrorIs(t, err, outgoingmessage.ErrNotFound)
	assert.False(t, called)
}

// A send step that saves Gmail's new address and a disconnect of the same
// account at once both finish: the step locks the account before the
// message, the order a disconnect takes them in.
func TestOutgoingSenderEmailDisconnect(t *testing.T) {
	// Given a send step holding the account's lock, about to save a new
	// address.
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)
	finish := postgrestest.HoldInCallback(t, o.conn, func(pause func() error) error {
		_, err := o.db.UpdateOutgoingMessage(t.Context(), created.ID, func(outgoingmessage.SendState) (outgoingmessage.Transition, error) {
			return outgoingmessage.Transition{
				Status:      outgoingmessage.StatusFailed,
				Failure:     outgoingmessage.FailureSenderChanged,
				SenderEmail: "alex.renamed@example.com",
			}, pause()
		})
		return err
	})

	// When the member disconnects the account meanwhile.
	disconnected := postgrestest.Blocked(t, o.conn, func() error {
		_, err := o.db.DeleteConnectedAccount(t.Context(), o.member, o.account)
		return err
	}, "the disconnect waits for the step")
	updateErr := finish()

	// Then the step saves, and the disconnect deletes the account and the
	// message after it, with no deadlock.
	require.NoError(t, updateErr)
	require.NoError(t, postgrestest.Receive(t, disconnected))
	assert.Equal(t, int64(0), o.countOutgoingMessages(t))
}

// Two steps of one send at once save one after the other: the second
// waits for the first and decides on the status it saved, so it never
// sends a message the first marked sending.
func TestOutgoingStepsOneAfterAnother(t *testing.T) {
	// Given a step holding the account's lock, about to mark the message
	// sending.
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)
	finish := postgrestest.HoldInCallback(t, o.conn, func(pause func() error) error {
		_, err := o.db.UpdateOutgoingMessage(t.Context(), created.ID, func(outgoingmessage.SendState) (outgoingmessage.Transition, error) {
			return outgoingmessage.Transition{Status: outgoingmessage.StatusSending}, pause()
		})
		return err
	})

	// When a second step of the message runs meanwhile.
	var seen outgoingmessage.Status
	second := postgrestest.Blocked(t, o.conn, func() error {
		_, err := o.db.UpdateOutgoingMessage(t.Context(), created.ID, func(state outgoingmessage.SendState) (outgoingmessage.Transition, error) {
			seen = state.Status
			return outgoingmessage.Transition{Status: state.Status}, nil
		})
		return err
	}, "the second step waits for the first")
	require.NoError(t, finish())

	// Then it sees the message sending.
	require.NoError(t, postgrestest.Receive(t, second))
	assert.Equal(t, outgoingmessage.StatusSending, seen)
}

// A deactivation in progress holds the read of the member until it
// commits, so the send sees it.
func TestOutgoingSenderDeactivated(t *testing.T) {
	// Given a deactivation that has locked the member and not committed.
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)
	deactivation, err := o.db.pool.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = deactivation.Rollback(context.Background()) })
	_, err = deactivation.Exec(t.Context(), "UPDATE users SET deactivated_at = now() WHERE id = $1", o.member)
	require.NoError(t, err)

	// When a send step updates the message meanwhile, and waits.
	var seen bool
	done := postgrestest.Blocked(t, o.conn, func() error {
		_, err := o.db.UpdateOutgoingMessage(t.Context(), created.ID, func(state outgoingmessage.SendState) (outgoingmessage.Transition, error) {
			seen = state.SenderDeactivated
			return outgoingmessage.Transition{Status: state.Status}, nil
		})
		return err
	})

	// Then, once the deactivation commits, it sees it.
	require.NoError(t, deactivation.Commit(t.Context()))
	require.NoError(t, <-done)
	assert.True(t, seen)
}

// A send, a connect, and a disconnect of the same account at once all
// finish: the send takes the member's lock before the message's, as the
// connect does before the account's and the disconnect the account's
// before the message's.
func TestOutgoingLockOrder(t *testing.T) {
	// Given a connect holding the member's lock, and a send waiting for it.
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)
	state := newConnectState(o.member, insertConnectingSession(t, o.conn, o.member), o.account)
	finishConnect := postgrestest.HoldInCallback(t, o.conn, func(pause func() error) error {
		return o.db.InsertConnectState(t.Context(), o.member, func([]time.Time) (connectedaccount.ConnectState, error) {
			return state, pause()
		})
	})
	sendDone := postgrestest.Blocked(t, o.conn, func() error {
		_, err := o.db.UpdateOutgoingMessage(t.Context(), created.ID, func(state outgoingmessage.SendState) (outgoingmessage.Transition, error) {
			return outgoingmessage.Transition{Status: outgoingmessage.StatusSending}, nil
		})
		return err
	})

	// When the account is disconnected, and then the connect goes on.
	disconnectErr := postgrestest.NotBlocked(t, o.conn, func() error {
		_, err := o.service.Disconnect(t.Context(), o.member, o.account)
		return err
	}, "the disconnect waited for the send")
	connectErr := finishConnect()

	// Then the disconnect wins without waiting, the send finds the message
	// gone, and nothing deadlocks.
	require.NoError(t, disconnectErr)
	require.ErrorIs(t, <-sendDone, outgoingmessage.ErrNotFound)
	if connectErr != nil {
		assert.NotContains(t, connectErr.Error(), "deadlock")
	}
}

// attempt returns the member's attempt to send now.
func (o outgoingMessagesTest) attempt() outgoingmessage.Attempt {
	now := microtime.Now().UTC()
	return outgoingmessage.Attempt{UserID: o.member, At: now, Since: now.Add(-24 * time.Hour)}
}

// countSendAttempts returns how many send attempts are kept for anyone.
func (o outgoingMessagesTest) countSendAttempts(t *testing.T) int64 {
	t.Helper()
	var count int64
	require.NoError(t, o.conn.QueryRow(t.Context(), "SELECT count(*) FROM send_attempts").Scan(&count))
	return count
}

// A repeated key returns the first message: no second message, job, or
// attempt.
func TestOutgoingMessageRepeat(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	draft := o.draft()
	first, err := o.messages.Create(t.Context(), o.member, draft)
	require.NoError(t, err)

	again, err := o.messages.Create(t.Context(), o.member, draft)

	require.NoError(t, err)
	assert.Equal(t, first, again)
	assert.Equal(t, int64(1), o.countOutgoingMessages(t))
	assert.Equal(t, []uuid.UUID{first.ID}, o.sendJobs(t))
	assert.Equal(t, int64(1), o.countSendAttempts(t))
}

// testMessage returns a message build may return, from sender with
// content, created at.
func testMessage(sender string, content outgoingmessage.Content, at time.Time) outgoingmessage.NewMessage {
	return outgoingmessage.NewMessage{
		From:            sender,
		Content:         content,
		AmplopMessageID: "<" + uuid.New().String() + "@example.com>",
		CreatedAt:       at,
	}
}

// holdSend starts a send of the member's draft with key and holds it in
// build, the member and the account locked, until the returned finish
// runs, or the test ends; finish returns the send's error.
func (o outgoingMessagesTest) holdSend(t *testing.T, key uuid.UUID) func() error {
	t.Helper()
	content := o.draft().Content
	attempt := o.attempt()
	return postgrestest.HoldInCallback(t, o.conn, func(pause func() error) error {
		request := outgoingmessage.Request{AccountID: o.account, Key: key}
		_, err := o.db.InsertOutgoingMessage(t.Context(), attempt, request, func(state outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
			return testMessage(state.Sender.Email, content, attempt.At), pause()
		})
		return err
	})
}

// startedSend is a send [outgoingMessagesTest.startSend] started. Its
// fields are set once done has sent.
type startedSend struct {
	done <-chan error
	// attempts are the attempts build was given.
	attempts []time.Time
	// built is whether build was called.
	built bool
}

// startSend starts a send of the member's draft with key, which must
// block on a lock the test holds, as [postgrestest.Blocked] says with why.
func (o outgoingMessagesTest) startSend(t *testing.T, key uuid.UUID, why string) *startedSend {
	t.Helper()
	content := o.draft().Content
	attempt := o.attempt()
	started := &startedSend{}
	started.done = postgrestest.Blocked(t, o.conn, func() error {
		request := outgoingmessage.Request{AccountID: o.account, Key: key}
		_, err := o.db.InsertOutgoingMessage(t.Context(), attempt, request, func(state outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
			started.attempts, started.built = state.Attempts, true
			return testMessage(state.Sender.Email, content, attempt.At), nil
		})
		return err
	}, why)
	return started
}

// A send during another send of the member waits for it, and is given
// its attempt, which the limit counts.
func TestOutgoingSendsCounted(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	finish := o.holdSend(t, uuid.New())

	second := o.startSend(t, uuid.New(), "the second send waits for the first")
	require.NoError(t, finish())

	require.NoError(t, postgrestest.Receive(t, second.done))
	assert.Len(t, second.attempts, 1, "the first send's attempt")
}

// A send during a deactivation of the member waits for it, then is
// refused before build.
func TestOutgoingSendDuringDeactivation(t *testing.T) {
	// Given a deactivation that has changed the member and not committed,
	// imitating identity's.
	o := newOutgoingMessagesTest(t)
	deactivation, err := o.db.pool.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = deactivation.Rollback(context.Background()) })
	_, err = deactivation.Exec(t.Context(), "UPDATE users SET deactivated_at = now() WHERE id = $1", o.member)
	require.NoError(t, err)

	// When the member sends meanwhile, and the deactivation commits.
	send := o.startSend(t, uuid.New(), "the send waits for the deactivation")
	require.NoError(t, deactivation.Commit(t.Context()))

	// Then the send is refused and saves nothing.
	require.ErrorIs(t, postgrestest.Receive(t, send.done), outgoingmessage.ErrDeactivated)
	assert.False(t, send.built)
	assert.Equal(t, int64(0), o.countOutgoingMessages(t))
}

// A repeat of a request during the first waits for it, then finds its
// key, before build: one message and one attempt are saved.
func TestOutgoingMessageRepeatWaits(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	key := uuid.New()
	finish := o.holdSend(t, key)

	second := o.startSend(t, key, "the repeat waits for the first request")
	require.NoError(t, finish())

	require.ErrorIs(t, postgrestest.Receive(t, second.done), outgoingmessage.ErrKeyExists)
	assert.False(t, second.built)
	assert.Equal(t, int64(1), o.countOutgoingMessages(t))
	assert.Equal(t, int64(1), o.countSendAttempts(t))
}

// A disconnect during a send waits for it, then deletes its message with
// the account.
func TestOutgoingDisconnectDuringSend(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	finish := o.holdSend(t, uuid.New())

	disconnected := postgrestest.Blocked(t, o.conn, func() error {
		_, err := o.db.DeleteConnectedAccount(t.Context(), o.member, o.account)
		return err
	}, "the disconnect waits for the send")
	require.NoError(t, finish())

	require.NoError(t, postgrestest.Receive(t, disconnected))
	assert.Equal(t, int64(0), o.countOutgoingMessages(t))
}

// A send step during a disconnect of the account waits for it, then
// finds the message gone, before update is called.
func TestOutgoingStepDuringDisconnect(t *testing.T) {
	// Given a disconnect that has deleted the account and not committed,
	// imitating DeleteConnectedAccount's delete.
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)
	disconnect, err := o.db.pool.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = disconnect.Rollback(context.Background()) })
	_, err = disconnect.Exec(t.Context(), "DELETE FROM connected_accounts WHERE id = $1", o.account)
	require.NoError(t, err)

	// When a step of the message runs meanwhile, and the disconnect
	// commits.
	called := false
	step := postgrestest.Blocked(t, o.conn, func() error {
		_, err := o.db.UpdateOutgoingMessage(t.Context(), created.ID, func(outgoingmessage.SendState) (outgoingmessage.Transition, error) {
			called = true
			return outgoingmessage.Transition{Status: outgoingmessage.StatusSending}, nil
		})
		return err
	}, "the step waits for the disconnect")
	require.NoError(t, disconnect.Commit(t.Context()))

	// Then the step finds no message.
	require.ErrorIs(t, postgrestest.Receive(t, step), outgoingmessage.ErrNotFound)
	assert.False(t, called)
}

// A key the member used is refused before the account or the limit: here
// the account does not exist, which a check in the other order would report.
func TestOutgoingMessageKeyExists(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	draft := o.draft()
	_, err := o.messages.Create(t.Context(), o.member, draft)
	require.NoError(t, err)
	called := false

	_, err = o.db.InsertOutgoingMessage(t.Context(), o.attempt(), outgoingmessage.Request{AccountID: o.otherAccount + 100, Key: draft.IdempotencyKey}, func(outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
		called = true
		return outgoingmessage.NewMessage{}, nil
	})

	require.ErrorIs(t, err, outgoingmessage.ErrKeyExists)
	assert.False(t, called)
}

// A key is the member's own: another member's request with it saves its own
// message, and neither member reads the other's by it.
func TestOutgoingKeyPerMember(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	draft := o.draft()
	mine, err := o.messages.Create(t.Context(), o.member, draft)
	require.NoError(t, err)
	draft.ConnectedAccountID = o.otherAccount

	theirs, err := o.messages.Create(t.Context(), o.otherMember, draft)

	require.NoError(t, err)
	assert.NotEqual(t, mine.ID, theirs.ID)
	read, _, err := o.db.ReadOutgoingMessageByKey(t.Context(), o.otherMember, draft.IdempotencyKey)
	require.NoError(t, err)
	assert.Equal(t, theirs.ID, read.ID)
}

// A request with the same key that did not wait for the member's lock and
// committed first still leaves one message for the key: the second request
// gets ErrKeyExists from the key's primary key, not an internal error.
func TestOutgoingMessageKeyRace(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	draft := o.draft()
	tx, err := o.db.pool.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	var first uuid.UUID
	require.NoError(t, tx.QueryRow(t.Context(), `INSERT INTO outgoing_messages (connected_account_id, from_address,
		to_addresses, cc_addresses, bcc_addresses, subject, body, amplop_message_id, created_at)
		VALUES ($1, 'alex@example.com', '[{"name": "", "address": "a@example.com"}]', '[]', '[]', '', '', '<x@example.com>', now())
		RETURNING id`, o.account).Scan(&first))
	_, err = tx.Exec(t.Context(), "INSERT INTO outgoing_message_keys (user_id, idempotency_key, message_id) VALUES ($1, $2, $3)",
		o.member, draft.IdempotencyKey, first)
	require.NoError(t, err)

	done := postgrestest.Blocked(t, o.conn, func() error {
		_, err := o.messages.Create(context.WithoutCancel(t.Context()), o.member, draft)
		return err
	})
	require.NoError(t, tx.Commit(t.Context()))

	require.ErrorIs(t, <-done, outgoingmessage.ErrKeyReused, "the first message has other content")
	assert.Equal(t, int64(1), o.countOutgoingMessages(t), "the second rolled back")
	assert.Equal(t, int64(0), o.countSendAttempts(t))
}

// The member's attempts are counted across their accounts, kept when an
// account is disconnected, and those no window counts are deleted.
func TestOutgoingMessageAttempts(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	old := microtime.Now().Add(-25 * time.Hour)
	_, err := o.conn.Exec(t.Context(), "INSERT INTO send_attempts (user_id, created_at) VALUES ($1, $2), ($3, $2)", o.member, old, o.otherMember)
	require.NoError(t, err)
	_, err = o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)

	_, err = o.service.Disconnect(t.Context(), o.member, o.account)
	require.NoError(t, err)

	var mine, others int64
	require.NoError(t, o.conn.QueryRow(t.Context(),
		"SELECT count(*) FILTER (WHERE user_id = $1), count(*) FILTER (WHERE user_id = $2) FROM send_attempts",
		o.member, o.otherMember).Scan(&mine, &others))
	assert.Equal(t, int64(1), mine, "the old attempt deleted, the new one kept after the disconnect")
	assert.Equal(t, int64(1), others, "another member's old attempt waits for their own send")
}

// Build gets the member's attempts in the window, and not another member's.
func TestOutgoingAttemptTimes(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	attempt := o.attempt()
	recent := attempt.At.Add(-time.Hour)
	_, err := o.conn.Exec(t.Context(),
		"INSERT INTO send_attempts (user_id, created_at) VALUES ($1, $2), ($1, $3), ($4, $2)",
		o.member, recent, attempt.Since, o.otherMember)
	require.NoError(t, err)
	var got []time.Time
	stop := errors.New("stop")

	_, err = o.db.InsertOutgoingMessage(t.Context(), attempt, outgoingmessage.Request{AccountID: o.account, Key: uuid.New()}, func(state outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
		got = state.Attempts
		return outgoingmessage.NewMessage{}, stop
	})

	require.ErrorIs(t, err, stop)
	require.Len(t, got, 1, "the one at Since no longer counts")
	assert.True(t, recent.Equal(got[0]))
}

func TestOutgoingDeactivated(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	_, err := o.conn.Exec(t.Context(), "UPDATE users SET deactivated_at = now() WHERE id = $1", o.member)
	require.NoError(t, err)

	_, err = o.messages.Create(t.Context(), o.member, o.draft())

	require.ErrorIs(t, err, outgoingmessage.ErrDeactivated)
	assert.Equal(t, int64(0), o.countOutgoingMessages(t))
}

// failedMessage saves a message from the member and ends it failed.
func (o outgoingMessagesTest) failedMessage(t *testing.T) outgoingmessage.Message {
	t.Helper()
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)
	_, err = o.conn.Exec(t.Context(), "UPDATE outgoing_messages SET status = 'failed', failure = 'gave-up' WHERE id = $1", created.ID)
	require.NoError(t, err)
	return created
}

// A copy is saved with its job and attempt, and the original names it; a
// second request returns the same copy.
func TestOutgoingMessageCopy(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	original := o.failedMessage(t)

	copied, err := o.messages.SendAgain(t.Context(), o.member, original.ID, nil)
	require.NoError(t, err)
	again, err := o.messages.SendAgain(t.Context(), o.member, original.ID, nil)
	require.NoError(t, err)

	assert.Equal(t, copied.ID, again.ID)
	assert.Equal(t, original.Content, copied.Content)
	assert.Equal(t, outgoingmessage.StatusWaiting, copied.Status)
	assert.ElementsMatch(t, []uuid.UUID{original.ID, copied.ID}, o.sendJobs(t))
	assert.Equal(t, int64(2), o.countSendAttempts(t), "the create and one copy")
	read, err := o.messages.Get(t.Context(), o.member, original.ID)
	require.NoError(t, err)
	assert.Equal(t, &copied.ID, read.SentAgainAs)
	assert.Equal(t, outgoingmessage.StatusFailed, read.Status)
}

// holdCopy starts sending original again and holds it in build, the
// member and the account locked, until the returned finish runs, or the
// test ends; finish returns the copy's error.
func (o outgoingMessagesTest) holdCopy(t *testing.T, original uuid.UUID) func() error {
	t.Helper()
	attempt := o.attempt()
	return postgrestest.HoldInCallback(t, o.conn, func(pause func() error) error {
		_, err := o.db.InsertOutgoingMessageCopy(t.Context(), attempt, original, func(state outgoingmessage.CopyState) (outgoingmessage.NewMessage, error) {
			return testMessage(state.Sender.Email, state.Original.Content, attempt.At), pause()
		})
		return err
	})
}

// A Send again during another of the message waits for it, then returns
// its copy without building one: one copy, with one attempt and job.
func TestOutgoingMessageCopyWaits(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	original := o.failedMessage(t)
	finish := o.holdCopy(t, original.ID)

	var returned outgoingmessage.Message
	built := false
	attempt := o.attempt()
	second := postgrestest.Blocked(t, o.conn, func() (err error) {
		returned, err = o.db.InsertOutgoingMessageCopy(t.Context(), attempt, original.ID, func(state outgoingmessage.CopyState) (outgoingmessage.NewMessage, error) {
			built = true
			return testMessage(state.Sender.Email, state.Original.Content, attempt.At), nil
		})
		return err
	}, "the second Send again waits for the first")
	require.NoError(t, finish())

	require.NoError(t, postgrestest.Receive(t, second))
	read, err := o.db.ReadOutgoingMessage(t.Context(), o.member, original.ID)
	require.NoError(t, err)

	assert.False(t, built)
	assert.Equal(t, &returned.ID, read.SentAgainAs, "the first's copy")
	assert.Equal(t, int64(2), o.countOutgoingMessages(t), "the original and one copy")
	assert.Len(t, o.sendJobs(t), 2, "the original's and the copy's")
	assert.Equal(t, int64(2), o.countSendAttempts(t), "the create and one copy")
}

// A disconnect during a Send again waits for it, then deletes the copy
// with the account.
func TestOutgoingDisconnectDuringCopy(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	original := o.failedMessage(t)
	finish := o.holdCopy(t, original.ID)

	disconnected := postgrestest.Blocked(t, o.conn, func() error {
		_, err := o.db.DeleteConnectedAccount(t.Context(), o.member, o.account)
		return err
	}, "the disconnect waits for the Send again")
	require.NoError(t, finish())

	require.NoError(t, postgrestest.Receive(t, disconnected))
	assert.Equal(t, int64(0), o.countOutgoingMessages(t))
}

// Build gets the original as saved and its account as it is now.
func TestOutgoingMessageCopyState(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	original := o.failedMessage(t)
	_, err := o.conn.Exec(t.Context(), "UPDATE connected_accounts SET email = 'alex.new@example.com' WHERE id = $1", o.account)
	require.NoError(t, err)
	var got outgoingmessage.CopyState
	stop := errors.New("stop")

	_, err = o.db.InsertOutgoingMessageCopy(t.Context(), o.attempt(), original.ID, func(state outgoingmessage.CopyState) (outgoingmessage.NewMessage, error) {
		got = state
		return outgoingmessage.NewMessage{}, stop
	})

	require.ErrorIs(t, err, stop)
	assert.Equal(t, original.ID, got.Original.ID)
	assert.Equal(t, outgoingmessage.StatusFailed, got.Original.Status)
	assert.Equal(t, "alex.new@example.com", got.Sender.Email)
	assert.Len(t, got.Attempts, 1)
	read, err := o.messages.Get(t.Context(), o.member, original.ID)
	require.NoError(t, err)
	assert.Nil(t, read.SentAgainAs, "a refusal links nothing")
}

func TestOutgoingCopyNotFound(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	original := o.failedMessage(t)

	_, err := o.messages.SendAgain(t.Context(), o.otherMember, original.ID, nil)
	require.ErrorIs(t, err, outgoingmessage.ErrNotFound)

	_, err = o.messages.SendAgain(t.Context(), o.member, uuid.New(), nil)
	require.ErrorIs(t, err, outgoingmessage.ErrNotFound)
}

// Only a failed or unknown message names a copy.
func TestOutgoingMessageCopyCheck(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)
	other, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)

	_, err = o.conn.Exec(t.Context(), "UPDATE outgoing_messages SET sent_again_as = $1 WHERE id = $2", other.ID, created.ID)

	assert.Equal(t, refusal{Constraint: "outgoing_messages_sent_again_as"}, refusedBy(err))
}

// Dismissing saves when on the member's own failed message, once, and the
// message can still be sent again.
func TestOutgoingMessageDismiss(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	original := o.failedMessage(t)
	at := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)

	dismissed, err := o.db.DismissOutgoingMessage(t.Context(), o.member, original.ID, at, func(message outgoingmessage.Message) (bool, error) {
		assert.Nil(t, message.DismissedAt)
		return true, nil
	})
	require.NoError(t, err)
	again, err := o.db.DismissOutgoingMessage(t.Context(), o.member, original.ID, at.Add(time.Hour), func(message outgoingmessage.Message) (bool, error) {
		return message.Outstanding(), nil
	})
	require.NoError(t, err)
	read, err := o.db.ReadOutgoingMessage(t.Context(), o.member, original.ID)
	require.NoError(t, err)
	copied, err := o.messages.SendAgain(t.Context(), o.member, original.ID, nil)
	require.NoError(t, err)
	listed, err := o.db.ListOutgoingMessages(t.Context(), o.member, 10)
	require.NoError(t, err)

	require.NotNil(t, dismissed.DismissedAt)
	assert.True(t, at.Equal(*dismissed.DismissedAt))
	assert.Equal(t, dismissed.DismissedAt, again.DismissedAt, "the first time stays")
	assert.Equal(t, dismissed, read)
	assert.Equal(t, outgoingmessage.StatusFailed, read.Status)
	require.Len(t, listed, 2)
	assert.Equal(t, copied.ID, listed[0].ID)
	assert.Equal(t, &copied.ID, listed[1].SentAgainAs)
	assert.Equal(t, dismissed.DismissedAt, listed[1].DismissedAt)
}

// holdDismissal starts dismissing the member's message original and holds
// its transaction, the row locked, until the returned finish runs, or the
// test ends; finish returns what it saved.
func (o outgoingMessagesTest) holdDismissal(t *testing.T, original uuid.UUID, at time.Time) func() (outgoingmessage.Message, error) {
	t.Helper()
	var message outgoingmessage.Message
	finish := postgrestest.HoldInCallback(t, o.db.pool, func(pause func() error) (err error) {
		message, err = o.db.DismissOutgoingMessage(t.Context(), o.member, original, at, func(outgoingmessage.Message) (bool, error) {
			return true, pause()
		})
		return err
	})
	return func() (outgoingmessage.Message, error) {
		err := finish()
		return message, err
	}
}

// A second Dismiss waits for the first and keeps its time.
func TestOutgoingMessageDismissSerializes(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	original := o.failedMessage(t)
	at := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)

	finish := o.holdDismissal(t, original.ID, at)
	var again outgoingmessage.Message
	second := postgrestest.Blocked(t, o.db.pool, func() (err error) {
		// Dismiss only a message not dismissed yet, as the service does.
		again, err = o.db.DismissOutgoingMessage(t.Context(), o.member, original.ID, microtime.Now(), func(m outgoingmessage.Message) (bool, error) {
			return m.DismissedAt == nil, nil
		})
		return err
	}, "the second Dismiss waits for the first")
	first, err := finish()
	require.NoError(t, err)

	require.NoError(t, postgrestest.Receive(t, second))
	require.NotNil(t, again.DismissedAt)
	assert.True(t, at.Equal(*again.DismissedAt), "the first time stays")
	assert.Equal(t, first.DismissedAt, again.DismissedAt)
}

// Another member's message, or none, is not found; an error from dismiss
// saves nothing.
func TestOutgoingMessageDismissRefused(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	original := o.failedMessage(t)
	dismiss := func(outgoingmessage.Message) (bool, error) { return true, nil }
	refused := errors.New("refused")

	_, otherErr := o.db.DismissOutgoingMessage(t.Context(), o.otherMember, original.ID, microtime.Now(), dismiss)
	_, missingErr := o.db.DismissOutgoingMessage(t.Context(), o.member, uuid.New(), microtime.Now(), dismiss)
	_, refusedErr := o.db.DismissOutgoingMessage(t.Context(), o.member, original.ID, microtime.Now(), func(outgoingmessage.Message) (bool, error) {
		return true, refused
	})
	read, err := o.db.ReadOutgoingMessage(t.Context(), o.member, original.ID)
	require.NoError(t, err)

	require.ErrorIs(t, otherErr, outgoingmessage.ErrNotFound)
	require.ErrorIs(t, missingErr, outgoingmessage.ErrNotFound)
	require.ErrorIs(t, refusedErr, refused)
	assert.Nil(t, read.DismissedAt)
}

// Only a failed or unknown message is dismissed.
func TestOutgoingMessageDismissCheck(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)

	_, err = o.conn.Exec(t.Context(), "UPDATE outgoing_messages SET dismissed_at = now() WHERE id = $1", created.ID)

	assert.Equal(t, refusal{Constraint: "outgoing_messages_dismissed_at"}, refusedBy(err))
}

// The list is the member's newest messages first, without bodies.
func TestOutgoingMessageList(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	var created []outgoingmessage.Message
	for range 3 {
		message, err := o.messages.Create(t.Context(), o.member, o.draft())
		require.NoError(t, err)
		created = append(created, message)
	}
	otherDraft := o.draft()
	otherDraft.ConnectedAccountID = o.otherAccount
	_, err := o.messages.Create(t.Context(), o.otherMember, otherDraft)
	require.NoError(t, err)

	listed, err := o.db.ListOutgoingMessages(t.Context(), o.member, 2)

	require.NoError(t, err)
	require.Len(t, listed, 2)
	assert.Equal(t, created[2].ID, listed[0].ID)
	assert.Equal(t, created[1].ID, listed[1].ID)
	assert.Empty(t, listed[0].Body)
	assert.Equal(t, created[2].Subject, listed[0].Subject)
	assert.Equal(t, created[2].To, listed[0].To)
}

// The list puts outstanding messages first, as [outgoingmessage.Message.Outstanding]
// says, so an old one needing the member stays listed past newer ones: for
// every status, sent again or dismissed or not.
func TestOutgoingMessageListOutstandingFirst(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	create := func(status, failure string, sentAgainAs *uuid.UUID, dismissedAt *time.Time) uuid.UUID {
		t.Helper()
		created, err := o.messages.Create(t.Context(), o.member, o.draft())
		require.NoError(t, err)
		_, err = o.conn.Exec(t.Context(), `UPDATE outgoing_messages SET status = $1, failure = NULLIF($2, ''),
			sent_at = CASE WHEN $1 = 'sent' THEN now() END,
			provider_message_id = CASE WHEN $1 = 'sent' THEN 'gmail-' || id END,
			provider_thread_id = CASE WHEN $1 = 'sent' THEN 'thread-1' END,
			sent_again_as = $3, dismissed_at = $5 WHERE id = $4`,
			status, failure, sentAgainAs, created.ID, dismissedAt)
		require.NoError(t, err)
		return created.ID
	}
	// In the order they are saved, oldest first; each copy is sent.
	failedOld := create("failed", "gave-up", nil, nil)
	unknownCopy := create("sent", "", nil, nil)
	failedCopy := create("sent", "", nil, nil)
	dismissedAt := microtime.Now()
	created := map[uuid.UUID]string{
		failedOld:   "failed",
		unknownCopy: "sent, a copy",
		failedCopy:  "sent, another copy",
	}
	for _, c := range []struct {
		status, failure, name string
		sentAgainAs           *uuid.UUID
		dismissedAt           *time.Time
	}{
		{"unknown", "", "unknown, sent again", &unknownCopy, nil},
		{"failed", "refused", "failed, sent again", &failedCopy, nil},
		{"waiting", "", "waiting", nil, nil},
		{"sending", "", "sending", nil, nil},
		{"unknown", "", "unknown", nil, nil},
		{"sent", "", "sent", nil, nil},
		{"failed", "refused", "failed, dismissed", nil, &dismissedAt},
		{"unknown", "", "unknown, dismissed", nil, &dismissedAt},
	} {
		created[create(c.status, c.failure, c.sentAgainAs, c.dismissedAt)] = c.name
	}

	listed, err := o.db.ListOutgoingMessages(t.Context(), o.member, len(created))
	require.NoError(t, err)
	shortList, err := o.db.ListOutgoingMessages(t.Context(), o.member, 4)
	require.NoError(t, err)

	var order []string
	for _, message := range listed {
		order = append(order, created[message.ID])
	}
	assert.Equal(t, []string{
		"unknown", "sending", "waiting", "failed",
		"unknown, dismissed", "failed, dismissed",
		"sent", "failed, sent again", "unknown, sent again", "sent, another copy", "sent, a copy",
	}, order)
	for i, message := range listed {
		assert.Equal(t, i < 4, message.Outstanding(), created[message.ID])
	}
	require.Len(t, shortList, 4)
	assert.Equal(t, failedOld, shortList[3].ID, "the oldest outstanding message outlasts newer sent ones")
}

// A read and the list carry the sending account as connected accounts read
// it now, which decides whether the message can be sent again.
func TestOutgoingMessageAccount(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)
	_, err = o.conn.Exec(t.Context(), "UPDATE connected_accounts SET needs_reconnect_since = now() WHERE id = $1", o.account)
	require.NoError(t, err)

	read, err := o.messages.Get(t.Context(), o.member, created.ID)
	require.NoError(t, err)
	listed, err := o.messages.List(t.Context(), o.member)
	require.NoError(t, err)

	assert.Equal(t, connectedaccount.StatusUsable, created.Account.Status)
	assert.Equal(t, connectedaccount.StatusNeedsReconnect, read.Account.Status)
	require.Len(t, listed, 1)
	assert.Equal(t, o.account, listed[0].Account.ID)
	assert.Equal(t, connectedaccount.StatusNeedsReconnect, listed[0].Account.Status)
}

// answered saves a synchronized message, providerID, in accountID, and
// returns its ID.
func (o outgoingMessagesTest) answered(t *testing.T, accountID int64, providerID string) uuid.UUID {
	t.Helper()
	_, err := o.db.UpdateSyncedMail(t.Context(), accountID, func(mailsync.SyncState) (mailsync.Change, error) {
		return mailsync.Change{State: running(1), Mailboxes: gmailMailboxes, Saved: []mailsync.Message{syncedMessage(providerID)}}, nil
	})
	require.NoError(t, err)
	var id uuid.UUID
	require.NoError(t, o.conn.QueryRow(t.Context(),
		"SELECT id FROM messages WHERE connected_account_id = $1 AND provider_message_id = $2", accountID, providerID).Scan(&id))
	return id
}

// reply is a reply every rule accepts, from the member's account to
// answeredID, with a new key.
func (o outgoingMessagesTest) reply(answeredID uuid.UUID) outgoingmessage.Reply {
	draft := o.draft()
	return outgoingmessage.Reply{
		ConnectedAccountID: o.account,
		IdempotencyKey:     uuid.New(),
		AnsweredMessageID:  answeredID,
		To:                 draft.To,
		Cc:                 draft.Cc,
		Bcc:                draft.Bcc,
		Body:               draft.Body,
	}
}

// A reply is saved with the answered message's subject, threading, and
// thread, and read back with them.
func TestOutgoingReply(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	answeredID := o.answered(t, o.account, "m1")

	created, err := o.messages.Reply(t.Context(), o.member, o.reply(answeredID))
	require.NoError(t, err)

	assert.Equal(t, "Re: Quarterly report", created.Subject)
	assert.Equal(t, outgoingmessage.Threading{
		InReplyTo:  "<report-m1@example.net>",
		References: []string{"<thread@example.com>", "<request@example.com>", "<report-m1@example.net>"},
	}, created.Threading)
	assert.Equal(t, "thread-m1", created.ProviderThreadID)
	read, err := o.messages.Get(t.Context(), o.member, created.ID)
	require.NoError(t, err)
	assert.Equal(t, created, read)
	listed, err := o.messages.List(t.Context(), o.member)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, created.Threading, listed[0].Threading)
}

// A new message is saved with no threading.
func TestOutgoingNoThreading(t *testing.T) {
	o := newOutgoingMessagesTest(t)

	created, err := o.messages.Create(t.Context(), o.member, o.draft())
	require.NoError(t, err)

	read, err := o.messages.Get(t.Context(), o.member, created.ID)
	require.NoError(t, err)
	assert.Equal(t, outgoingmessage.Threading{References: []string{}}, read.Threading)
	assert.Empty(t, read.ProviderThreadID)
}

// Another member's message, or one gone, is not answered: nothing is saved
// or counted.
func TestOutgoingReplyNotFound(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	theirs := o.answered(t, o.otherAccount, "m1")

	for name, answeredID := range map[string]uuid.UUID{"another member's": theirs, "none": uuid.New()} {
		t.Run(name, func(t *testing.T) {
			_, err := o.messages.Reply(t.Context(), o.member, o.reply(answeredID))

			require.ErrorIs(t, err, outgoingmessage.ErrAnsweredNotFound)
			assert.Equal(t, int64(0), o.countOutgoingMessages(t))
			assert.Equal(t, int64(0), o.countSendAttempts(t))
		})
	}
}

// A repeated reply returns the first, even after a sync deleted the
// answered message; the key keeps which message it answered.
func TestOutgoingReplyRepeat(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	answeredID := o.answered(t, o.account, "m1")
	reply := o.reply(answeredID)
	first, err := o.messages.Reply(t.Context(), o.member, reply)
	require.NoError(t, err)
	_, err = o.conn.Exec(t.Context(), "DELETE FROM messages WHERE id = $1", answeredID)
	require.NoError(t, err)

	again, err := o.messages.Reply(t.Context(), o.member, reply)
	require.NoError(t, err)
	assert.Equal(t, first, again)

	reply.AnsweredMessageID = uuid.New()
	_, err = o.messages.Reply(t.Context(), o.member, reply)
	require.ErrorIs(t, err, outgoingmessage.ErrKeyReused)
	draft := o.draft()
	draft.IdempotencyKey = reply.IdempotencyKey
	draft.Subject = first.Subject
	_, err = o.messages.Create(t.Context(), o.member, draft)
	require.ErrorIs(t, err, outgoingmessage.ErrKeyReused)
	assert.Equal(t, int64(1), o.countOutgoingMessages(t))
}

// A reply keeps its thread through every status a send saves, and a send
// again copies its threading.
func TestOutgoingReplyThreadKept(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	created, err := o.messages.Reply(t.Context(), o.member, o.reply(o.answered(t, o.account, "m1")))
	require.NoError(t, err)

	for _, next := range []outgoingmessage.Transition{
		{Status: outgoingmessage.StatusSending},
		{Status: outgoingmessage.StatusWaiting},
		{Status: outgoingmessage.StatusFailed, Failure: outgoingmessage.FailureRefused},
	} {
		saved, err := o.db.UpdateOutgoingMessage(t.Context(), created.ID, func(outgoingmessage.SendState) (outgoingmessage.Transition, error) {
			return next, nil
		})
		require.NoError(t, err)
		assert.Equal(t, "thread-m1", saved.ProviderThreadID, string(next.Status))
	}

	copied, err := o.messages.SendAgain(t.Context(), o.member, created.ID, nil)
	require.NoError(t, err)
	assert.Equal(t, created.Threading, copied.Threading)
	assert.Equal(t, "thread-m1", copied.ProviderThreadID)
	assert.Equal(t, created.Subject, copied.Subject)
}

// The table refuses an In-Reply-To without angle brackets, a missing
// References list, and one longer than 50; msgid.Writable, not the table,
// decides which msg-ids are written.
func TestOutgoingReplyColumns(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	cases := []struct {
		name, set string
		refusal   refusal
	}{
		{"in-reply-to without brackets", "in_reply_to = 'a@example.com'", refusal{Constraint: "outgoing_messages_in_reply_to_check"}},
		{"references not a list", "internet_references = NULL", refusal{NotNull: "internet_references"}},
		{"too many references", "internet_references = array_fill('<a@example.com>'::text, ARRAY[51])", refusal{Constraint: "outgoing_messages_internet_references_check"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// A message of the case's own, as in TestOutgoingMessageSentState.
			created, err := o.messages.Create(t.Context(), o.member, o.draft())
			require.NoError(t, err)

			_, err = o.conn.Exec(t.Context(), "UPDATE outgoing_messages SET "+c.set+" WHERE id = $1", created.ID)

			assert.Equal(t, c.refusal, refusedBy(err))
		})
	}
}
