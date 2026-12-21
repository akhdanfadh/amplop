package outgoingmessage

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/util/memberid"
)

// sendNow is the clock of every send test.
var sendNow = time.Date(2026, 11, 9, 10, 31, 0, 0, time.UTC)

func (m *memoryStorage) ReadOutgoingMessageToSend(_ context.Context, messageID uuid.UUID) (Message, error) {
	for _, message := range m.messages {
		if message.ID == messageID {
			return message, nil
		}
	}
	return Message{}, ErrNotFound
}

func (m *memoryStorage) UpdateOutgoingMessage(ctx context.Context, messageID uuid.UUID, update func(SendState) (Transition, error)) (Message, error) {
	// A database refuses work for a cancelled context, too.
	if err := ctx.Err(); err != nil {
		return Message{}, err
	}
	for i, message := range m.messages {
		if message.ID != messageID {
			continue
		}
		next, err := update(SendState{Message: message, SenderDeactivated: m.deactivated})
		if err != nil {
			return Message{}, err
		}
		message.Status, message.Failure, message.SentAt = next.Status, next.Failure, next.SentAt
		message.ProviderMessageID = next.Sent.ProviderMessageID
		if next.Sent.ProviderThreadID != "" {
			message.ProviderThreadID = next.Sent.ProviderThreadID
		}
		m.messages[i] = message
		if next.SenderEmail != "" {
			account := m.accounts[message.ConnectedAccountID]
			account.sender.Email = next.SenderEmail
			m.accounts[message.ConnectedAccountID] = account
		}
		return message, nil
	}
	return Message{}, ErrNotFound
}

// fakeTokens answers every Token with err, or a token.
type fakeTokens struct {
	err error
}

func (f *fakeTokens) Token(context.Context, int64) (connectedaccount.AccessToken, error) {
	if f.err != nil {
		return connectedaccount.AccessToken{}, f.err
	}
	return connectedaccount.NewAccessToken("access-1"), nil
}

// fakeProvider answers like Gmail as set, and records what it was asked.
type fakeProvider struct {
	mailbox    Mailbox
	mailboxErr error
	sent       Sent
	sendErr    error
	found      Sent
	findErr    error

	// during runs inside Send, e.g. to stop the step while the request is
	// out.
	during func()

	sends      []string
	threadIDs  []string
	sendCtxErr error
	finds      []string
}

func (f *fakeProvider) Mailbox(context.Context, connectedaccount.AccessToken) (Mailbox, error) {
	return f.mailbox, f.mailboxErr
}

func (f *fakeProvider) Send(ctx context.Context, _ connectedaccount.AccessToken, raw []byte, threadID string) (Sent, error) {
	f.sends = append(f.sends, string(raw))
	f.threadIDs = append(f.threadIDs, threadID)
	if f.during != nil {
		f.during()
	}
	f.sendCtxErr = ctx.Err()
	return f.sent, f.sendErr
}

func (f *fakeProvider) FindSent(_ context.Context, _ connectedaccount.AccessToken, historyID, amplopMessageID string) (Sent, error) {
	f.finds = append(f.finds, historyID+" "+amplopMessageID)
	return f.found, f.findErr
}

// sendTest is a saved message, waiting, with its storage, token access,
// Gmail, and the steps that send it.
type sendTest struct {
	storage  *memoryStorage
	tokens   *fakeTokens
	provider *fakeProvider
	sending  *Sending
	message  Message
}

func newSendTest(t *testing.T) *sendTest {
	t.Helper()
	storage := newMemoryStorage()
	storage.answered[answeredID] = testAnswered()
	message, err := NewService(storage, memoryAccounts{storage}, func() time.Time { return sendNow }).Create(t.Context(), memberid.From(3), testDraft())
	require.NoError(t, err)
	tokens := &fakeTokens{}
	provider := &fakeProvider{
		mailbox: Mailbox{Email: "me@gmail.com", HistoryID: "1200"},
		sent:    Sent{ProviderMessageID: "gm-1", ProviderThreadID: "th-1"},
	}
	return &sendTest{
		storage:  storage,
		tokens:   tokens,
		provider: provider,
		sending:  NewSending(storage, tokens, provider, func() time.Time { return sendNow }),
		message:  message,
	}
}

// read returns the message as storage keeps it now.
func (s *sendTest) read(t *testing.T) Message {
	t.Helper()
	message, err := s.storage.ReadOutgoingMessageToSend(t.Context(), s.message.ID)
	require.NoError(t, err)
	return message
}

// setStatus saves status for the message, as an earlier step would have.
func (s *sendTest) setStatus(t *testing.T, status Status) {
	t.Helper()
	_, err := s.storage.UpdateOutgoingMessage(t.Context(), s.message.ID, func(SendState) (Transition, error) {
		return Transition{Status: status}, nil
	})
	require.NoError(t, err)
}

func TestPrepare(t *testing.T) {
	s := newSendTest(t)

	prepared, err := s.sending.PrepareSend(t.Context(), s.message.ID)

	require.NoError(t, err)
	assert.Equal(t, Preparation{Status: StatusWaiting, HistoryID: "1200"}, prepared)
	assert.Equal(t, StatusWaiting, s.read(t).Status)
}

// Each error that stops all work for the account ends the message with
// its own failure.
func TestPrepareStopErrors(t *testing.T) {
	cases := []struct {
		err  error
		want Failure
	}{
		{connectedaccount.ErrNeedsReconnect, FailureNeedsReconnect},
		{connectedaccount.ErrTokenUnreadable, FailureTokenUnreadable},
		{connectedaccount.ErrDeactivated, FailureDeactivated},
	}
	for _, c := range cases {
		t.Run(string(c.want), func(t *testing.T) {
			s := newSendTest(t)
			s.tokens.err = c.err

			prepared, err := s.sending.PrepareSend(t.Context(), s.message.ID)

			require.NoError(t, err)
			assert.Equal(t, StatusFailed, prepared.Status)
			assert.Equal(t, c.want, s.read(t).Failure)
		})
	}
}

// An error that may pass leaves the message waiting for the retry.
func TestPrepareRetryable(t *testing.T) {
	cases := map[string]func(*sendTest){
		"token":   func(s *sendTest) { s.tokens.err = errors.New("google unavailable") },
		"mailbox": func(s *sendTest) { s.provider.mailboxErr = errors.New("gmail unavailable") },
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			s := newSendTest(t)
			set(s)

			_, err := s.sending.PrepareSend(t.Context(), s.message.ID)
			require.Error(t, err)
			_, err = s.sending.SendPrepared(t.Context(), s.message.ID)

			require.Error(t, err)
			assert.Equal(t, StatusWaiting, s.read(t).Status)
		})
	}
}

// A message whose account was disconnected is gone; nothing is left to do.
func TestPrepareGone(t *testing.T) {
	s := newSendTest(t)
	s.tokens.err = connectedaccount.ErrNotFound

	prepared, err := s.sending.PrepareSend(t.Context(), s.message.ID)
	require.NoError(t, err)
	assert.Equal(t, Preparation{}, prepared)

	prepared, err = s.sending.PrepareSend(t.Context(), uuid.New())
	require.NoError(t, err)
	assert.Equal(t, Preparation{}, prepared)
}

func TestSend(t *testing.T) {
	s := newSendTest(t)

	status, err := s.sending.SendPrepared(t.Context(), s.message.ID)

	require.NoError(t, err)
	assert.Equal(t, StatusSent, status)
	saved := s.read(t)
	assert.Equal(t, "gm-1", saved.ProviderMessageID)
	assert.Equal(t, "th-1", saved.ProviderThreadID)
	require.NotNil(t, saved.SentAt)
	assert.Equal(t, sendNow, *saved.SentAt)
	require.Len(t, s.provider.sends, 1)
	assert.Contains(t, s.provider.sends[0], "X-Amplop-Message-Id: "+s.message.AmplopMessageID)
}

// Gmail's answers that say the message was not sent end it failed.
func TestSendRefused(t *testing.T) {
	cases := []struct {
		err  error
		want Failure
	}{
		{ErrRefused, FailureRefused},
		{ErrSendingLimit, FailureSendingLimit},
	}
	for _, c := range cases {
		t.Run(string(c.want), func(t *testing.T) {
			s := newSendTest(t)
			s.provider.sendErr = c.err

			status, err := s.sending.SendPrepared(t.Context(), s.message.ID)

			require.NoError(t, err)
			assert.Equal(t, StatusFailed, status)
			assert.Equal(t, c.want, s.read(t).Failure)
		})
	}
}

// Gmail's address may differ in letter case only: the same account.
func TestSendAddressCase(t *testing.T) {
	s := newSendTest(t)
	s.provider.mailbox.Email = "Me@Gmail.com"

	status, err := s.sending.SendPrepared(t.Context(), s.message.ID)

	require.NoError(t, err)
	assert.Equal(t, StatusSent, status)
}

// A renamed account is not sent from: the message fails, and the account
// takes Gmail's address, so the member's next message shows it. The step
// that sends checks, so a rename after an earlier step is caught too.
func TestSendSenderChanged(t *testing.T) {
	s := newSendTest(t)
	prepared, err := s.sending.PrepareSend(t.Context(), s.message.ID)
	require.NoError(t, err)
	require.Equal(t, StatusWaiting, prepared.Status)
	s.provider.mailbox.Email = "Me.Renamed@gmail.com"

	status, err := s.sending.SendPrepared(t.Context(), s.message.ID)

	require.NoError(t, err)
	assert.Equal(t, StatusFailed, status)
	assert.Equal(t, FailureSenderChanged, s.read(t).Failure)
	assert.Equal(t, "me.renamed@gmail.com", s.storage.accounts[5].sender.Email)
	assert.Empty(t, s.provider.sends)
}

// A member deactivated after the token was taken, read again when the
// message is marked sending, stops the send.
func TestSendDeactivated(t *testing.T) {
	s := newSendTest(t)
	s.storage.deactivated = true

	status, err := s.sending.SendPrepared(t.Context(), s.message.ID)

	require.NoError(t, err)
	assert.Equal(t, StatusFailed, status)
	assert.Equal(t, FailureDeactivated, s.read(t).Failure)
	assert.Empty(t, s.provider.sends)
}

// A send that did not reach Gmail leaves the message waiting, so the retry
// sends it.
func TestSendNotSent(t *testing.T) {
	s := newSendTest(t)
	s.provider.sendErr = ErrNotSent

	_, err := s.sending.SendPrepared(t.Context(), s.message.ID)

	require.ErrorIs(t, err, ErrNotSent)
	assert.Equal(t, StatusWaiting, s.read(t).Status)
}

// A stop while the request is out, e.g. the worker shutting down, cancels
// neither the request nor saving its answer, so it never makes an answered
// send, or one that did not leave, unknown.
func TestSendStopped(t *testing.T) {
	cases := []struct {
		name    string
		sendErr error
		status  Status
	}{
		{"sent", nil, StatusSent},
		{"not sent", ErrNotSent, StatusWaiting},
		{"refused", ErrRefused, StatusFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newSendTest(t)
			s.provider.sendErr = tc.sendErr
			ctx, stop := context.WithCancel(t.Context())
			s.provider.during = stop

			_, _ = s.sending.SendPrepared(ctx, s.message.ID)

			require.NoError(t, s.provider.sendCtxErr, "the request was cancelled")
			assert.Equal(t, tc.status, s.read(t).Status)
		})
	}
}

// An unanswered send leaves the message sending for the check, and a
// repeat of the step never sends again.
func TestSendUnanswered(t *testing.T) {
	s := newSendTest(t)
	s.provider.sendErr = ErrUnanswered

	status, err := s.sending.SendPrepared(t.Context(), s.message.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusSending, status)

	status, err = s.sending.SendPrepared(t.Context(), s.message.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusSending, status)
	assert.Len(t, s.provider.sends, 1, "a message that may have been sent is checked, not sent again")
}

// A step repeated after a crash between Gmail's answer and saving it finds
// the message sending and sends nothing.
func TestSendRepeatAfterCrash(t *testing.T) {
	s := newSendTest(t)
	s.setStatus(t, StatusSending)

	status, err := s.sending.SendPrepared(t.Context(), s.message.ID)

	require.NoError(t, err)
	assert.Equal(t, StatusSending, status)
	assert.Empty(t, s.provider.sends)
}

// A message that ended is left as it is.
func TestSendEnded(t *testing.T) {
	s := newSendTest(t)
	_, err := s.sending.SendPrepared(t.Context(), s.message.ID)
	require.NoError(t, err)

	status, err := s.sending.SendPrepared(t.Context(), s.message.ID)

	require.NoError(t, err)
	assert.Equal(t, StatusSent, status)
	assert.Len(t, s.provider.sends, 1)
}

// A stop error before sending ends the message failed, with nothing sent.
func TestSendStopError(t *testing.T) {
	s := newSendTest(t)
	s.tokens.err = connectedaccount.ErrNeedsReconnect

	status, err := s.sending.SendPrepared(t.Context(), s.message.ID)

	require.NoError(t, err)
	assert.Equal(t, StatusFailed, status)
	assert.Equal(t, FailureNeedsReconnect, s.read(t).Failure)
	assert.Empty(t, s.provider.sends)
}

// A message the check finds keeps Gmail's own time for it, not the
// check's, which runs minutes later.
func TestCheckFound(t *testing.T) {
	s := newSendTest(t)
	s.setStatus(t, StatusSending)
	gmailTime := sendNow.Add(-2 * time.Minute)
	s.provider.found = Sent{ProviderMessageID: "gm-2", ProviderThreadID: "th-2", At: gmailTime}

	status, err := s.sending.CheckSent(t.Context(), s.message.ID, "1200")

	require.NoError(t, err)
	assert.Equal(t, StatusSent, status)
	message := s.read(t)
	assert.Equal(t, "gm-2", message.ProviderMessageID)
	require.NotNil(t, message.SentAt)
	assert.Equal(t, gmailTime, *message.SentAt)
	assert.Equal(t, []string{"1200 " + s.message.AmplopMessageID}, s.provider.finds)
}

// Not finding the message, or not being able to tell, ends it unknown:
// never sent again.
func TestCheckNotFound(t *testing.T) {
	for _, findErr := range []error{ErrSentNotFound, ErrCheckIncomplete} {
		t.Run(findErr.Error(), func(t *testing.T) {
			s := newSendTest(t)
			s.setStatus(t, StatusSending)
			s.provider.findErr = findErr

			status, err := s.sending.CheckSent(t.Context(), s.message.ID, "1200")

			require.NoError(t, err)
			assert.Equal(t, StatusUnknown, status)
			assert.Empty(t, s.provider.sends)
		})
	}
}

// Without a token the check cannot tell, so the message ends unknown.
func TestCheckStopError(t *testing.T) {
	s := newSendTest(t)
	s.setStatus(t, StatusSending)
	s.tokens.err = connectedaccount.ErrDeactivated

	status, err := s.sending.CheckSent(t.Context(), s.message.ID, "1200")

	require.NoError(t, err)
	assert.Equal(t, StatusUnknown, status)
	assert.Empty(t, s.read(t).Failure)
}

// A check that fails for a reason that may pass is retried, the message
// still sending.
func TestCheckRetryable(t *testing.T) {
	s := newSendTest(t)
	s.setStatus(t, StatusSending)
	s.provider.findErr = errors.New("gmail unavailable")

	_, err := s.sending.CheckSent(t.Context(), s.message.ID, "1200")

	require.Error(t, err)
	assert.Equal(t, StatusSending, s.read(t).Status)
}

// Giving up fails a waiting message, which was not sent, and leaves a
// sending one unknown, which may have been.
func TestGiveUp(t *testing.T) {
	cases := []struct {
		from    Status
		want    Status
		failure Failure
	}{
		{StatusWaiting, StatusFailed, FailureGaveUp},
		{StatusSending, StatusUnknown, ""},
	}
	for _, c := range cases {
		t.Run(string(c.from), func(t *testing.T) {
			s := newSendTest(t)
			s.setStatus(t, c.from)

			status, err := s.sending.GiveUpSend(t.Context(), s.message.ID)

			require.NoError(t, err)
			assert.Equal(t, c.want, status)
			assert.Equal(t, c.failure, s.read(t).Failure)
		})
	}
}

// A reply goes into the thread it was saved for; a new message into none.
func TestSendThread(t *testing.T) {
	s := newSendTest(t)
	reply, err := NewService(s.storage, memoryAccounts{s.storage}, func() time.Time { return sendNow }).Reply(t.Context(), memberid.From(3), testReply())
	require.NoError(t, err)

	_, err = s.sending.SendPrepared(t.Context(), s.message.ID)
	require.NoError(t, err)
	status, err := s.sending.SendPrepared(t.Context(), reply.ID)

	require.NoError(t, err)
	assert.Equal(t, StatusSent, status)
	assert.Equal(t, []string{"", "t-1"}, s.provider.threadIDs)
	assert.Contains(t, s.provider.sends[1], "In-Reply-To: <c@example.com>")
}
