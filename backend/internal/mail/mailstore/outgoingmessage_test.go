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
	"amplop/internal/util/memberid"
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
// a connected account. Its tests call the store alone: the rules of
// outgoing messages are held over HTTP.
type outgoingMessagesTest struct {
	connectedAccountsTest
	account      int64
	otherAccount int64
}

func newOutgoingMessagesTest(t *testing.T) outgoingMessagesTest {
	t.Helper()
	c := newConnectedAccountsTest(t)
	_, err := c.conn.Exec(t.Context(), "CREATE TABLE test_outgoing_message_jobs (message_id uuid NOT NULL)")
	require.NoError(t, err)
	c.db = New(c.db.pool, fakeSendJobs{})
	account, err := c.insert(t, c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)
	other, err := c.insert(t, c.otherMember, blairIdentity, "refresh-2")
	require.NoError(t, err)
	return outgoingMessagesTest{connectedAccountsTest: c, account: account.ID, otherAccount: other.ID}
}

// testContent is content with one address in To, none in Cc, and two in
// Bcc.
func testContent() outgoingmessage.Content {
	return outgoingmessage.Content{
		To:      []string{"Ann@example.com"},
		Cc:      []string{},
		Bcc:     []string{"cat@example.com", "dan@example.com"},
		Subject: "Lunch on Friday",
		Body:    "Are you free?",
	}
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

// attempt returns the member's attempt to send now.
func (o outgoingMessagesTest) attempt() outgoingmessage.Attempt {
	return o.attemptOf(o.member)
}

// attemptOf returns userID's attempt to send now.
func (o outgoingMessagesTest) attemptOf(userID int64) outgoingmessage.Attempt {
	now := microtime.Now().UTC()
	return outgoingmessage.Attempt{MemberID: memberid.From(userID), At: now, Since: now.Add(-24 * time.Hour)}
}

// save saves [testContent] as the member's message from their account,
// under a new key, through storage, and returns it.
func (o outgoingMessagesTest) save(t *testing.T) outgoingmessage.Message {
	t.Helper()
	return o.saveAs(t, o.member, outgoingmessage.Request{AccountID: o.account, Key: uuid.New()})
}

// saveAs saves [testContent] as userID's message for request through
// storage, and returns it.
func (o outgoingMessagesTest) saveAs(t *testing.T, userID int64, request outgoingmessage.Request) outgoingmessage.Message {
	t.Helper()
	attempt := o.attemptOf(userID)
	saved, _, err := o.db.InsertOutgoingMessage(t.Context(), attempt, request, func(state outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
		return testMessage(state.Sender.Email, testContent(), attempt.At), nil
	})
	require.NoError(t, err)
	return saved
}

// countOutgoingMessages returns how many messages are saved for anyone.
func (o outgoingMessagesTest) countOutgoingMessages(t *testing.T) int64 {
	t.Helper()
	var count int64
	require.NoError(t, o.conn.QueryRow(t.Context(), "SELECT count(*) FROM outgoing_messages").Scan(&count))
	return count
}

// countSendAttempts returns how many send attempts are kept for anyone.
func (o outgoingMessagesTest) countSendAttempts(t *testing.T) int64 {
	t.Helper()
	var count int64
	require.NoError(t, o.conn.QueryRow(t.Context(), "SELECT count(*) FROM send_attempts").Scan(&count))
	return count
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

// A message is saved as build returns it, waiting, from the account, with
// no threading, and read back the same; no request saved it before.
func TestOutgoingMessageStorage(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	at := time.Date(2031, 5, 6, 7, 8, 9, 0, time.UTC)
	attempt := o.attempt()
	var built outgoingmessage.NewMessage

	saved, repeated, err := o.db.InsertOutgoingMessage(t.Context(), attempt, outgoingmessage.Request{AccountID: o.account, Key: uuid.New()}, func(state outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
		built = testMessage(state.Sender.Email, testContent(), at)
		return built, nil
	})
	require.NoError(t, err)

	assert.Nil(t, repeated, "a new message")
	assert.Equal(t, o.account, saved.ConnectedAccountID)
	assert.Equal(t, "alex@example.com", saved.From)
	assert.Equal(t, testContent(), saved.Content)
	assert.Equal(t, built.AmplopMessageID, saved.AmplopMessageID)
	assert.Equal(t, outgoingmessage.StatusWaiting, saved.Status)
	assert.Empty(t, saved.Failure)
	assert.Empty(t, saved.ProviderMessageID)
	assert.Nil(t, saved.SentAt)
	assert.Equal(t, at, saved.CreatedAt.UTC())
	read, err := o.db.ReadOutgoingMessage(t.Context(), memberid.From(o.member), saved.ID)
	require.NoError(t, err)
	assert.Equal(t, saved, read)
	assert.Equal(t, outgoingmessage.Threading{References: []string{}}, read.Threading)
	assert.Empty(t, read.ProviderThreadID)
}

func TestOutgoingMessageBuildError(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	refused := errors.New("refused")

	_, _, err := o.db.InsertOutgoingMessage(t.Context(), o.attempt(), outgoingmessage.Request{AccountID: o.account, Key: uuid.New()}, func(outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
		return outgoingmessage.NewMessage{}, refused
	})

	require.ErrorIs(t, err, refused)
	assert.Equal(t, int64(0), o.countOutgoingMessages(t))
	assert.Equal(t, int64(0), o.countSendAttempts(t), "a refusal counts no attempt")
}

// Build gets the sending account as saved: its address, whether Google
// refused its token, and the sealed token, which the service checks a key
// still opens.
func TestOutgoingMessageSender(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	stop := errors.New("stop")
	sender := func() outgoingmessage.CreateState {
		t.Helper()
		var got outgoingmessage.CreateState
		_, _, err := o.db.InsertOutgoingMessage(t.Context(), o.attempt(), outgoingmessage.Request{AccountID: o.account, Key: uuid.New()}, func(state outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
			got = state
			return outgoingmessage.NewMessage{}, stop
		})
		require.ErrorIs(t, err, stop)
		return got
	}

	usable := sender()
	_, err := o.conn.Exec(t.Context(), "UPDATE connected_accounts SET needs_reconnect_since = now() WHERE id = $1", o.account)
	require.NoError(t, err)
	stale := sender()

	assert.Equal(t, o.account, usable.Sender.ConnectedAccountID)
	assert.Equal(t, "alex@example.com", usable.Sender.Email)
	assert.False(t, usable.Sender.NeedsReconnect)
	keyID, ciphertext := o.storedCiphertext(t, o.account)
	assert.Equal(t, keyID, usable.Sender.Credential.KeyID)
	assert.Equal(t, ciphertext, usable.Sender.Credential.Ciphertext)
	assert.Empty(t, usable.Attempts)
	assert.Nil(t, usable.Answered)
	assert.True(t, stale.Sender.NeedsReconnect)
}

func TestOutgoingMessageDisconnect(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	saved := o.save(t)

	_, err := o.db.DeleteConnectedAccount(t.Context(), memberid.From(o.member), o.account)
	require.NoError(t, err)

	_, err = o.db.ReadOutgoingMessage(t.Context(), memberid.From(o.member), saved.ID)
	require.ErrorIs(t, err, outgoingmessage.ErrNotFound)
	assert.Equal(t, int64(0), o.countOutgoingMessages(t))
}

// A reconnect that changes the account's email leaves a saved message's
// sender as it was.
func TestOutgoingMessageRenamed(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	saved := o.save(t)
	renamed := connectedaccount.Identity{Subject: alexIdentity.Subject, Email: "alex.renamed@example.com"}

	_, err := o.reconnect(t, o.member, o.account, renamed, "refresh-3")
	require.NoError(t, err)

	read, err := o.db.ReadOutgoingMessage(t.Context(), memberid.From(o.member), saved.ID)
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
			saved := o.save(t)

			_, err := o.conn.Exec(t.Context(), "UPDATE outgoing_messages SET "+c.set+" WHERE id = $1", saved.ID)

			assert.Equal(t, refusal{Constraint: c.constraint}, refusedBy(err))
		})
	}

	saved := o.save(t)
	_, err := o.conn.Exec(t.Context(), `UPDATE outgoing_messages SET status = 'sent', sent_at = now(),
		provider_message_id = 'gmail-1', provider_thread_id = 'thread-1' WHERE id = $1`, saved.ID)
	require.NoError(t, err)
}

// Recipients are kept as JMAP's EmailAddress, as synchronized mail keeps
// them.
func TestOutgoingMessageJSON(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	saved := o.save(t)

	var to, cc, bcc string
	require.NoError(t, o.conn.QueryRow(t.Context(),
		"SELECT to_addresses::text, cc_addresses::text, bcc_addresses::text FROM outgoing_messages WHERE id = $1",
		saved.ID).Scan(&to, &cc, &bcc))

	assert.JSONEq(t, `[{"name": "", "address": "Ann@example.com"}]`, to)
	assert.JSONEq(t, `[]`, cc)
	assert.JSONEq(t, `[{"name": "", "address": "cat@example.com"}, {"name": "", "address": "dan@example.com"}]`, bcc)
}

// Saving a message saves its send job with it.
func TestOutgoingMessageJob(t *testing.T) {
	o := newOutgoingMessagesTest(t)

	saved := o.save(t)

	assert.Equal(t, []uuid.UUID{saved.ID}, o.sendJobs(t))
}

// A job that cannot be saved rolls the message back, so no message waits
// without one.
func TestOutgoingMessageJobFails(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	db := New(o.db.pool, fakeSendJobs{err: errors.New("dbos down")})
	attempt := o.attempt()

	_, _, err := db.InsertOutgoingMessage(t.Context(), attempt, outgoingmessage.Request{AccountID: o.account, Key: uuid.New()}, func(state outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
		return testMessage(state.Sender.Email, testContent(), attempt.At), nil
	})

	require.ErrorContains(t, err, "dbos down")
	assert.Equal(t, int64(0), o.countOutgoingMessages(t))
}

// The job reads a message whoever owns it.
func TestOutgoingMessageToSend(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	saved := o.save(t)

	read, err := o.db.ReadOutgoingMessageToSend(t.Context(), saved.ID)
	require.NoError(t, err)
	assert.Equal(t, saved, read)

	_, err = o.db.ReadOutgoingMessageToSend(t.Context(), uuid.New())
	require.ErrorIs(t, err, outgoingmessage.ErrNotFound)
}

// A transition saves the state update decides, read under the account's
// lock.
func TestOutgoingMessageUpdate(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	saved := o.save(t)
	sentAt := time.Date(2026, 11, 9, 10, 31, 0, 0, time.UTC)

	var seen outgoingmessage.Message
	updated, err := o.db.UpdateOutgoingMessage(t.Context(), saved.ID, func(current outgoingmessage.SendState) (outgoingmessage.Transition, bool, error) {
		seen = current.Message
		assert.False(t, current.SenderDeactivated)
		return outgoingmessage.Transition{
			Status: outgoingmessage.StatusSent,
			Sent:   outgoingmessage.Sent{ProviderMessageID: "gm-1", ProviderThreadID: "th-1"},
			SentAt: &sentAt,
		}, true, nil
	})

	require.NoError(t, err)
	assert.Equal(t, saved, seen)
	assert.Equal(t, outgoingmessage.StatusSent, updated.Status)
	assert.Equal(t, "gm-1", updated.ProviderMessageID)
	assert.Equal(t, "th-1", updated.ProviderThreadID)
	require.NotNil(t, updated.SentAt)
	assert.True(t, sentAt.Equal(*updated.SentAt))
	read, err := o.db.ReadOutgoingMessage(t.Context(), memberid.From(o.member), saved.ID)
	require.NoError(t, err)
	assert.Equal(t, updated, read)
}

// An update that asks for no save writes nothing, every column of a sent
// message included, and returns the message as read.
func TestOutgoingMessageUpdateUnsaved(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	saved := o.save(t)
	sentAt := time.Date(2026, 11, 9, 10, 31, 0, 0, time.UTC)
	sent, err := o.db.UpdateOutgoingMessage(t.Context(), saved.ID, func(outgoingmessage.SendState) (outgoingmessage.Transition, bool, error) {
		return outgoingmessage.Transition{
			Status: outgoingmessage.StatusSent,
			Sent:   outgoingmessage.Sent{ProviderMessageID: "gm-1", ProviderThreadID: "th-1"},
			SentAt: &sentAt,
		}, true, nil
	})
	require.NoError(t, err)
	row := func() string {
		t.Helper()
		var columns string
		require.NoError(t, o.conn.QueryRow(t.Context(), "SELECT to_jsonb(om)::text FROM outgoing_messages om WHERE id = $1", saved.ID).Scan(&columns))
		return columns
	}
	before := row()

	unsaved, err := o.db.UpdateOutgoingMessage(t.Context(), saved.ID, func(outgoingmessage.SendState) (outgoingmessage.Transition, bool, error) {
		return outgoingmessage.Transition{}, false, nil
	})

	require.NoError(t, err)
	assert.Equal(t, sent, unsaved)
	assert.JSONEq(t, before, row())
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
		saved := o.save(t)

		updated, err := o.db.UpdateOutgoingMessage(t.Context(), saved.ID, func(outgoingmessage.SendState) (outgoingmessage.Transition, bool, error) {
			return outgoingmessage.Transition{Status: outgoingmessage.StatusFailed, Failure: failure}, true, nil
		})

		require.NoError(t, err, string(failure))
		assert.Equal(t, failure, updated.Failure)
	}
}

// An error from update saves nothing.
func TestOutgoingUpdateError(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	saved := o.save(t)
	refused := errors.New("refused")

	_, err := o.db.UpdateOutgoingMessage(t.Context(), saved.ID, func(outgoingmessage.SendState) (outgoingmessage.Transition, bool, error) {
		return outgoingmessage.Transition{}, true, refused
	})

	require.ErrorIs(t, err, refused)
	read, err := o.db.ReadOutgoingMessageToSend(t.Context(), saved.ID)
	require.NoError(t, err)
	assert.Equal(t, saved, read)
}

// A message that went, e.g. with its account, cannot change.
func TestOutgoingMessageUpdateGone(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	called := false

	_, err := o.db.UpdateOutgoingMessage(t.Context(), uuid.New(), func(outgoingmessage.SendState) (outgoingmessage.Transition, bool, error) {
		called = true
		return outgoingmessage.Transition{}, true, nil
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
	saved := o.save(t)
	finish := postgrestest.HoldInCallback(t, o.conn, func(pause func() error) error {
		_, err := o.db.UpdateOutgoingMessage(t.Context(), saved.ID, func(outgoingmessage.SendState) (outgoingmessage.Transition, bool, error) {
			return outgoingmessage.Transition{
				Status:      outgoingmessage.StatusFailed,
				Failure:     outgoingmessage.FailureSenderChanged,
				SenderEmail: "alex.renamed@example.com",
			}, true, pause()
		})
		return err
	})

	// When the member disconnects the account meanwhile.
	disconnected := postgrestest.Blocked(t, o.conn, func() error {
		_, err := o.db.DeleteConnectedAccount(t.Context(), memberid.From(o.member), o.account)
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
	saved := o.save(t)
	finish := postgrestest.HoldInCallback(t, o.conn, func(pause func() error) error {
		_, err := o.db.UpdateOutgoingMessage(t.Context(), saved.ID, func(outgoingmessage.SendState) (outgoingmessage.Transition, bool, error) {
			return outgoingmessage.Transition{Status: outgoingmessage.StatusSending}, true, pause()
		})
		return err
	})

	// When a second step of the message runs meanwhile.
	var seen outgoingmessage.Status
	second := postgrestest.Blocked(t, o.conn, func() error {
		_, err := o.db.UpdateOutgoingMessage(t.Context(), saved.ID, func(state outgoingmessage.SendState) (outgoingmessage.Transition, bool, error) {
			seen = state.Status
			return outgoingmessage.Transition{Status: state.Status}, true, nil
		})
		return err
	}, "the second step waits for the first")
	require.NoError(t, finish())

	// Then it sees the message sending.
	require.NoError(t, postgrestest.Receive(t, second))
	assert.Equal(t, outgoingmessage.StatusSending, seen)
}

// A step reads whether the sending member is deactivated, so it does no
// provider work for one.
func TestOutgoingSenderDeactivated(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	saved := o.save(t)
	_, err := o.conn.Exec(t.Context(), "UPDATE users SET deactivated_at = now() WHERE id = $1", o.member)
	require.NoError(t, err)

	var seen bool
	_, err = o.db.UpdateOutgoingMessage(t.Context(), saved.ID, func(state outgoingmessage.SendState) (outgoingmessage.Transition, bool, error) {
		seen = state.SenderDeactivated
		return outgoingmessage.Transition{Status: state.Status}, true, nil
	})

	require.NoError(t, err)
	assert.True(t, seen)
}

// A step waiting for another step of the account sees a deactivation
// that committed meanwhile.
func TestOutgoingStepDeactivatedDuringWait(t *testing.T) {
	// Given a step of one message holding the account's lock.
	o := newOutgoingMessagesTest(t)
	first := o.save(t)
	second := o.save(t)
	finish := postgrestest.HoldInCallback(t, o.conn, func(pause func() error) error {
		_, err := o.db.UpdateOutgoingMessage(t.Context(), first.ID, func(state outgoingmessage.SendState) (outgoingmessage.Transition, bool, error) {
			return outgoingmessage.Transition{Status: state.Status}, true, pause()
		})
		return err
	})

	// When a step of the other message waits for it, and the member is
	// deactivated meanwhile.
	var seen bool
	step := postgrestest.Blocked(t, o.conn, func() error {
		_, err := o.db.UpdateOutgoingMessage(t.Context(), second.ID, func(state outgoingmessage.SendState) (outgoingmessage.Transition, bool, error) {
			seen = state.SenderDeactivated
			return outgoingmessage.Transition{Status: state.Status}, true, nil
		})
		return err
	}, "the step waits for the other step")
	_, err := o.conn.Exec(t.Context(), "UPDATE users SET deactivated_at = now() WHERE id = $1", o.member)
	require.NoError(t, err)
	require.NoError(t, finish())

	// Then the waiting step sees the member deactivated.
	require.NoError(t, postgrestest.Receive(t, step))
	assert.True(t, seen)
}

// A repeated key returns the member's message for it and the request that
// saved it, before build: no second message, job, or attempt.
func TestOutgoingMessageRepeat(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	request := outgoingmessage.Request{AccountID: o.account, Key: uuid.New()}
	first := o.saveAs(t, o.member, request)
	built := false

	again, saved, err := o.db.InsertOutgoingMessage(t.Context(), o.attempt(), request, func(state outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
		built = true
		return testMessage(state.Sender.Email, testContent(), microtime.Now()), nil
	})

	require.NoError(t, err)
	assert.Equal(t, first, again)
	assert.Equal(t, &request, saved)
	assert.False(t, built)
	assert.Equal(t, int64(1), o.countOutgoingMessages(t))
	assert.Equal(t, []uuid.UUID{first.ID}, o.sendJobs(t))
	assert.Equal(t, int64(1), o.countSendAttempts(t))
}

// holdSend starts a send of the member's draft with key and holds it in
// build, the member and the account locked, until the returned finish
// runs, or the test ends; finish returns the send's error.
func (o outgoingMessagesTest) holdSend(t *testing.T, key uuid.UUID) func() error {
	t.Helper()
	attempt := o.attempt()
	return postgrestest.HoldInCallback(t, o.conn, func(pause func() error) error {
		request := outgoingmessage.Request{AccountID: o.account, Key: key}
		_, _, err := o.db.InsertOutgoingMessage(t.Context(), attempt, request, func(state outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
			return testMessage(state.Sender.Email, testContent(), attempt.At), pause()
		})
		return err
	})
}

// startedSend is a send [outgoingMessagesTest.startSend] started. Its
// fields are set once done has sent.
type startedSend struct {
	done <-chan error
	// message is the message the send returned.
	message outgoingmessage.Message
	// attempts are the attempts build was given.
	attempts []time.Time
	// built is whether build was called.
	built bool
}

// startSend starts a send of the member's draft with key, which must
// block on a lock the test holds, as [postgrestest.Blocked] says with why.
func (o outgoingMessagesTest) startSend(t *testing.T, key uuid.UUID, why string) *startedSend {
	t.Helper()
	attempt := o.attempt()
	started := &startedSend{}
	started.done = postgrestest.Blocked(t, o.conn, func() error {
		request := outgoingmessage.Request{AccountID: o.account, Key: key}
		message, _, err := o.db.InsertOutgoingMessage(t.Context(), attempt, request, func(state outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
			started.attempts, started.built = state.Attempts, true
			return testMessage(state.Sender.Email, testContent(), attempt.At), nil
		})
		started.message = message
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
	require.ErrorIs(t, postgrestest.Receive(t, send.done), connectedaccount.ErrDeactivated)
	assert.False(t, send.built)
	assert.Equal(t, int64(0), o.countOutgoingMessages(t))
}

// A repeat of a request during the first waits for it, then finds its
// key and returns its message, before build: one message and one attempt
// are saved.
func TestOutgoingMessageRepeatWaits(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	key := uuid.New()
	finish := o.holdSend(t, key)

	second := o.startSend(t, key, "the repeat waits for the first request")
	require.NoError(t, finish())

	require.NoError(t, postgrestest.Receive(t, second.done))
	assert.False(t, second.built)
	var saved uuid.UUID
	require.NoError(t, o.conn.QueryRow(t.Context(), "SELECT id FROM outgoing_messages").Scan(&saved))
	assert.Equal(t, saved, second.message.ID, "the first request's message")
	assert.Equal(t, int64(1), o.countOutgoingMessages(t))
	assert.Equal(t, int64(1), o.countSendAttempts(t))
}

// A disconnect during a send waits for it, then deletes its message with
// the account.
func TestOutgoingDisconnectDuringSend(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	finish := o.holdSend(t, uuid.New())

	disconnected := postgrestest.Blocked(t, o.conn, func() error {
		_, err := o.db.DeleteConnectedAccount(t.Context(), memberid.From(o.member), o.account)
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
	saved := o.save(t)
	disconnect, err := o.db.pool.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = disconnect.Rollback(context.Background()) })
	_, err = disconnect.Exec(t.Context(), "DELETE FROM connected_accounts WHERE id = $1", o.account)
	require.NoError(t, err)

	// When a step of the message runs meanwhile, and the disconnect
	// commits.
	called := false
	step := postgrestest.Blocked(t, o.conn, func() error {
		_, err := o.db.UpdateOutgoingMessage(t.Context(), saved.ID, func(outgoingmessage.SendState) (outgoingmessage.Transition, bool, error) {
			called = true
			return outgoingmessage.Transition{Status: outgoingmessage.StatusSending}, true, nil
		})
		return err
	}, "the step waits for the disconnect")
	require.NoError(t, disconnect.Commit(t.Context()))

	// Then the step finds no message.
	require.ErrorIs(t, postgrestest.Receive(t, step), outgoingmessage.ErrNotFound)
	assert.False(t, called)
}

// A key the member used finds its message before the account or the
// limit is read: here the account does not exist, which a check in the
// other order would report. The request that saved it comes back to
// compare.
func TestOutgoingMessageKeyExists(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	key := uuid.New()
	first := o.saveAs(t, o.member, outgoingmessage.Request{AccountID: o.account, Key: key})
	called := false

	again, saved, err := o.db.InsertOutgoingMessage(t.Context(), o.attempt(), outgoingmessage.Request{AccountID: o.otherAccount + 100, Key: key}, func(outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
		called = true
		return outgoingmessage.NewMessage{}, nil
	})

	require.NoError(t, err)
	assert.Equal(t, first.ID, again.ID)
	assert.Equal(t, &outgoingmessage.Request{AccountID: o.account, Key: key}, saved)
	assert.False(t, called)
}

// The member's attempts are counted across their accounts, kept when an
// account is disconnected, and those no window counts are deleted.
func TestOutgoingMessageAttempts(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	old := microtime.Now().Add(-25 * time.Hour)
	_, err := o.conn.Exec(t.Context(), "INSERT INTO send_attempts (user_id, created_at) VALUES ($1, $2), ($3, $2)", o.member, old, o.otherMember)
	require.NoError(t, err)
	o.save(t)

	_, err = o.db.DeleteConnectedAccount(t.Context(), memberid.From(o.member), o.account)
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

	_, _, err = o.db.InsertOutgoingMessage(t.Context(), attempt, outgoingmessage.Request{AccountID: o.account, Key: uuid.New()}, func(state outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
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

	_, _, err = o.db.InsertOutgoingMessage(t.Context(), o.attempt(), outgoingmessage.Request{AccountID: o.account, Key: uuid.New()}, func(state outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
		return testMessage(state.Sender.Email, testContent(), microtime.Now()), nil
	})

	require.ErrorIs(t, err, connectedaccount.ErrDeactivated)
	assert.Equal(t, int64(0), o.countOutgoingMessages(t))
}

// failedMessage saves a message from the member and ends it failed.
func (o outgoingMessagesTest) failedMessage(t *testing.T) outgoingmessage.Message {
	t.Helper()
	saved := o.save(t)
	_, err := o.conn.Exec(t.Context(), "UPDATE outgoing_messages SET status = 'failed', failure = 'gave-up' WHERE id = $1", saved.ID)
	require.NoError(t, err)
	saved.Status, saved.Failure = outgoingmessage.StatusFailed, outgoingmessage.FailureGaveUp
	return saved
}

// sendAgain saves a copy of the member's message original with its
// content through storage, and returns the copy, whether build was called,
// and whether storage found the copy made before.
func (o outgoingMessagesTest) sendAgain(t *testing.T, original uuid.UUID) (outgoingmessage.Message, bool, bool) {
	t.Helper()
	attempt := o.attempt()
	built := false
	copied, repeated, err := o.db.InsertOutgoingMessageCopy(t.Context(), attempt, original, func(state outgoingmessage.CopyState) (outgoingmessage.NewMessage, error) {
		built = true
		return testMessage(state.Sender.Email, state.Original.Content, attempt.At), nil
	})
	require.NoError(t, err)
	return copied, built, repeated
}

// A copy is saved with its job and attempt, and the original names it; a
// second request returns the same copy, made before, without building one.
func TestOutgoingMessageCopy(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	original := o.failedMessage(t)

	copied, _, repeatedFirst := o.sendAgain(t, original.ID)
	again, builtAgain, repeatedAgain := o.sendAgain(t, original.ID)

	assert.Equal(t, copied, again)
	assert.False(t, builtAgain)
	assert.False(t, repeatedFirst, "a new copy")
	assert.True(t, repeatedAgain)
	assert.Equal(t, original.Content, copied.Content)
	assert.Equal(t, outgoingmessage.StatusWaiting, copied.Status)
	assert.ElementsMatch(t, []uuid.UUID{original.ID, copied.ID}, o.sendJobs(t))
	assert.Equal(t, int64(2), o.countSendAttempts(t), "the first message and one copy")
	read, err := o.db.ReadOutgoingMessage(t.Context(), memberid.From(o.member), original.ID)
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
		_, _, err := o.db.InsertOutgoingMessageCopy(t.Context(), attempt, original, func(state outgoingmessage.CopyState) (outgoingmessage.NewMessage, error) {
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
	built, repeated := false, false
	attempt := o.attempt()
	second := postgrestest.Blocked(t, o.conn, func() (err error) {
		returned, repeated, err = o.db.InsertOutgoingMessageCopy(t.Context(), attempt, original.ID, func(state outgoingmessage.CopyState) (outgoingmessage.NewMessage, error) {
			built = true
			return testMessage(state.Sender.Email, state.Original.Content, attempt.At), nil
		})
		return err
	}, "the second Send again waits for the first")
	require.NoError(t, finish())

	require.NoError(t, postgrestest.Receive(t, second))
	read, err := o.db.ReadOutgoingMessage(t.Context(), memberid.From(o.member), original.ID)
	require.NoError(t, err)

	assert.False(t, built)
	assert.True(t, repeated)
	assert.Equal(t, &returned.ID, read.SentAgainAs, "the first's copy")
	assert.Equal(t, int64(2), o.countOutgoingMessages(t), "the original and one copy")
	assert.Len(t, o.sendJobs(t), 2, "the original's and the copy's")
	assert.Equal(t, int64(2), o.countSendAttempts(t), "the first message and one copy")
}

// A disconnect during a Send again waits for it, then deletes the copy
// with the account.
func TestOutgoingDisconnectDuringCopy(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	original := o.failedMessage(t)
	finish := o.holdCopy(t, original.ID)

	disconnected := postgrestest.Blocked(t, o.conn, func() error {
		_, err := o.db.DeleteConnectedAccount(t.Context(), memberid.From(o.member), o.account)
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

	_, _, err = o.db.InsertOutgoingMessageCopy(t.Context(), o.attempt(), original.ID, func(state outgoingmessage.CopyState) (outgoingmessage.NewMessage, error) {
		got = state
		return outgoingmessage.NewMessage{}, stop
	})

	require.ErrorIs(t, err, stop)
	assert.Equal(t, original.ID, got.Original.ID)
	assert.Equal(t, outgoingmessage.StatusFailed, got.Original.Status)
	assert.Equal(t, "alex.new@example.com", got.Sender.Email)
	assert.Len(t, got.Attempts, 1)
	read, err := o.db.ReadOutgoingMessage(t.Context(), memberid.From(o.member), original.ID)
	require.NoError(t, err)
	assert.Nil(t, read.SentAgainAs, "a refusal links nothing")
}

// Only a failed or unknown message names a copy.
func TestOutgoingMessageCopyCheck(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	saved := o.save(t)
	other := o.save(t)

	_, err := o.conn.Exec(t.Context(), "UPDATE outgoing_messages SET sent_again_as = $1 WHERE id = $2", other.ID, saved.ID)

	assert.Equal(t, refusal{Constraint: "outgoing_messages_sent_again_as"}, refusedBy(err))
}

// Dismissing saves when on the member's own failed message, once, and the
// message can still be sent again.
func TestOutgoingMessageDismiss(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	original := o.failedMessage(t)
	at := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)

	dismissed, err := o.db.DismissOutgoingMessage(t.Context(), memberid.From(o.member), original.ID, at, func(message outgoingmessage.Message) (bool, error) {
		assert.Nil(t, message.DismissedAt)
		return true, nil
	})
	require.NoError(t, err)
	again, err := o.db.DismissOutgoingMessage(t.Context(), memberid.From(o.member), original.ID, at.Add(time.Hour), func(message outgoingmessage.Message) (bool, error) {
		return message.Outstanding(), nil
	})
	require.NoError(t, err)
	read, err := o.db.ReadOutgoingMessage(t.Context(), memberid.From(o.member), original.ID)
	require.NoError(t, err)
	copied, _, _ := o.sendAgain(t, original.ID)
	listed, err := o.db.ListOutgoingMessages(t.Context(), memberid.From(o.member), 10)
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
		message, err = o.db.DismissOutgoingMessage(t.Context(), memberid.From(o.member), original, at, func(outgoingmessage.Message) (bool, error) {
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
		again, err = o.db.DismissOutgoingMessage(t.Context(), memberid.From(o.member), original.ID, microtime.Now(), func(m outgoingmessage.Message) (bool, error) {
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

// A message that does not exist is not found; an error from dismiss saves
// nothing.
func TestOutgoingMessageDismissRefused(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	original := o.failedMessage(t)
	dismiss := func(outgoingmessage.Message) (bool, error) { return true, nil }
	refused := errors.New("refused")

	_, missingErr := o.db.DismissOutgoingMessage(t.Context(), memberid.From(o.member), uuid.New(), microtime.Now(), dismiss)
	_, refusedErr := o.db.DismissOutgoingMessage(t.Context(), memberid.From(o.member), original.ID, microtime.Now(), func(outgoingmessage.Message) (bool, error) {
		return true, refused
	})
	read, err := o.db.ReadOutgoingMessage(t.Context(), memberid.From(o.member), original.ID)
	require.NoError(t, err)

	require.ErrorIs(t, missingErr, outgoingmessage.ErrNotFound)
	require.ErrorIs(t, refusedErr, refused)
	assert.Nil(t, read.DismissedAt)
}

// Only a failed or unknown message is dismissed.
func TestOutgoingMessageDismissCheck(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	saved := o.save(t)

	_, err := o.conn.Exec(t.Context(), "UPDATE outgoing_messages SET dismissed_at = now() WHERE id = $1", saved.ID)

	assert.Equal(t, refusal{Constraint: "outgoing_messages_dismissed_at"}, refusedBy(err))
}

// The list reads no message's body, which may be 100,000 characters and
// which a list does not show; the API leaves it out whatever the store
// returns, so only this test sees it.
func TestOutgoingMessageList(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	saved := o.save(t)

	listed, err := o.db.ListOutgoingMessages(t.Context(), memberid.From(o.member), 2)

	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, saved.ID, listed[0].ID)
	assert.NotEmpty(t, saved.Body)
	assert.Empty(t, listed[0].Body)
}

// The list puts outstanding messages first, as [outgoingmessage.Message.Outstanding]
// says, so an old one needing the member stays listed past newer ones: for
// every status, sent again or dismissed or not.
func TestOutgoingMessageListOutstandingFirst(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	create := func(status, failure string, sentAgainAs *uuid.UUID, dismissedAt *time.Time) uuid.UUID {
		t.Helper()
		saved := o.save(t)
		_, err := o.conn.Exec(t.Context(), `UPDATE outgoing_messages SET status = $1, failure = NULLIF($2, ''),
			sent_at = CASE WHEN $1 = 'sent' THEN now() END,
			provider_message_id = CASE WHEN $1 = 'sent' THEN 'gmail-' || id END,
			provider_thread_id = CASE WHEN $1 = 'sent' THEN 'thread-1' END,
			sent_again_as = $3, dismissed_at = $5 WHERE id = $4`,
			status, failure, sentAgainAs, saved.ID, dismissedAt)
		require.NoError(t, err)
		return saved.ID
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

	listed, err := o.db.ListOutgoingMessages(t.Context(), memberid.From(o.member), len(created))
	require.NoError(t, err)
	shortList, err := o.db.ListOutgoingMessages(t.Context(), memberid.From(o.member), 4)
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

// replyThreading is what [TestOutgoingReply]'s build saves.
var replyThreading = outgoingmessage.Threading{
	InReplyTo:  "<report-m1@example.net>",
	References: []string{"<thread@example.com>", "<request@example.com>", "<report-m1@example.net>"},
}

// saveReply saves a reply to the member's synchronized message answeredID
// from their account, under key, with [replyThreading] in the answered
// message's thread, and returns it and what build was given.
func (o outgoingMessagesTest) saveReply(t *testing.T, answeredID, key uuid.UUID) (outgoingmessage.Message, *outgoingmessage.Answered) {
	t.Helper()
	attempt := o.attempt()
	var answered *outgoingmessage.Answered
	saved, _, err := o.db.InsertOutgoingMessage(t.Context(), attempt, outgoingmessage.Request{AccountID: o.account, Key: key, AnsweredID: &answeredID}, func(state outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
		answered = state.Answered
		next := testMessage(state.Sender.Email, testContent(), attempt.At)
		next.Threading = replyThreading
		next.ProviderThreadID = state.Answered.ProviderThreadID
		return next, nil
	})
	require.NoError(t, err)
	return saved, answered
}

// Build gets the answered message as synchronized, and a reply is saved
// with its threading and thread, and read and listed back with them.
func TestOutgoingReply(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	answeredID := o.answered(t, o.account, "m1")

	saved, answered := o.saveReply(t, answeredID, uuid.New())

	require.NotNil(t, answered)
	assert.Equal(t, outgoingmessage.Answered{
		ConnectedAccountID: o.account,
		ProviderThreadID:   "thread-m1",
		Subject:            "Quarterly report",
		InternetMessageID:  "<report-m1@example.net>",
		InReplyTo:          []string{"<request@example.com>"},
		References:         []string{"<thread@example.com>", "<request@example.com>"},
	}, *answered)
	assert.Equal(t, replyThreading, saved.Threading)
	assert.Equal(t, "thread-m1", saved.ProviderThreadID)
	read, err := o.db.ReadOutgoingMessage(t.Context(), memberid.From(o.member), saved.ID)
	require.NoError(t, err)
	assert.Equal(t, saved, read)
	listed, err := o.db.ListOutgoingMessages(t.Context(), memberid.From(o.member), 10)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, replyThreading, listed[0].Threading)
}

// A repeated reply finds its key before the answered message is read, so
// it is answered even after a sync deleted that message; the key keeps
// which message it answered.
func TestOutgoingReplyRepeat(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	answeredID := o.answered(t, o.account, "m1")
	key := uuid.New()
	first, _ := o.saveReply(t, answeredID, key)
	_, err := o.conn.Exec(t.Context(), "DELETE FROM messages WHERE id = $1", answeredID)
	require.NoError(t, err)

	again, request, err := o.db.InsertOutgoingMessage(t.Context(), o.attempt(), outgoingmessage.Request{AccountID: o.account, Key: key, AnsweredID: &answeredID}, func(outgoingmessage.CreateState) (outgoingmessage.NewMessage, error) {
		return outgoingmessage.NewMessage{}, errors.New("a repeat builds nothing")
	})

	require.NoError(t, err)
	assert.Equal(t, first, again)
	assert.Equal(t, &outgoingmessage.Request{AccountID: o.account, Key: key, AnsweredID: &answeredID}, request)
}

// A reply keeps its thread through every status a send saves.
func TestOutgoingReplyThreadKept(t *testing.T) {
	o := newOutgoingMessagesTest(t)
	saved, _ := o.saveReply(t, o.answered(t, o.account, "m1"), uuid.New())

	for _, next := range []outgoingmessage.Transition{
		{Status: outgoingmessage.StatusSending},
		{Status: outgoingmessage.StatusWaiting},
		{Status: outgoingmessage.StatusFailed, Failure: outgoingmessage.FailureRefused},
	} {
		updated, err := o.db.UpdateOutgoingMessage(t.Context(), saved.ID, func(outgoingmessage.SendState) (outgoingmessage.Transition, bool, error) {
			return next, true, nil
		})
		require.NoError(t, err)
		assert.Equal(t, "thread-m1", updated.ProviderThreadID, string(next.Status))
	}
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
			saved := o.save(t)

			_, err := o.conn.Exec(t.Context(), "UPDATE outgoing_messages SET "+c.set+" WHERE id = $1", saved.ID)

			assert.Equal(t, c.refusal, refusedBy(err))
		})
	}
}
