package googleemulator

import (
	"encoding/base64"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

// sendPath is the Gmail call that sends a message, which the tests hold.
const sendPath = "/gmail/v1/users/me/messages/send"

// startSending starts an emulator, connects alex@example.com, and returns
// a Gmail client for alex and a function that sends a message in a
// goroutine of its own, whose result arrives on the channel it returns.
func startSending(t *testing.T) (*Emulator, *gmail.Service, func() <-chan sendResult) {
	t.Helper()
	e, cfg := startTestEmulator(t)
	token := connect(t, e, cfg, "alex@example.com")
	service, err := gmail.NewService(t.Context(),
		option.WithTokenSource(cfg.TokenSource(t.Context(), token)),
		option.WithEndpoint(e.BaseURL.String()+"/"))
	require.NoError(t, err)
	raw := base64.URLEncoding.EncodeToString([]byte("From: alex@example.com\r\nTo: blair@example.com\r\nSubject: Held\r\n\r\nHi.\r\n"))
	send := func() <-chan sendResult {
		result := make(chan sendResult, 1)
		go func() {
			sent, err := service.Users.Messages.Send("me", &gmail.Message{Raw: raw}).Context(t.Context()).Do()
			result <- sendResult{sent, err}
		}()
		return result
	}
	return e, service, send
}

type sendResult struct {
	sent *gmail.Message
	err  error
}

// messagesTotal returns how many messages alex's mailbox holds.
func messagesTotal(t *testing.T, service *gmail.Service) int64 {
	t.Helper()
	profile, err := service.Users.GetProfile("me").Context(t.Context()).Do()
	require.NoError(t, err)
	return profile.MessagesTotal
}

// A held reply waits while the emulator already has the message and other
// requests pass; [HeldReply.Release] sends it on, and a later send is not
// held.
func TestHoldRelease(t *testing.T) {
	e, service, send := startSending(t)
	held := e.Hold(t, http.MethodPost, sendPath)

	result := send()
	held.Accepted(t)

	assert.Equal(t, int64(2), messagesTotal(t, service), "the seeded message and the sent one")
	select {
	case got := <-result:
		require.FailNow(t, "the reply reached the client while held", "%+v", got)
	default:
	}

	held.Release(t)
	got := <-result
	require.NoError(t, got.err)
	assert.NotEmpty(t, got.sent.Id)

	again := <-send()
	require.NoError(t, again.err)
	assert.Equal(t, int64(3), messagesTotal(t, service))
}

// [HeldReply.Drop] closes the client's connection: the emulator sent the
// message, and the client gets no answer at all.
func TestHoldDrop(t *testing.T) {
	e, service, send := startSending(t)
	held := e.Hold(t, http.MethodPost, sendPath)

	result := send()
	held.Drop(t)

	got := <-result
	require.Error(t, got.err)
	var answered *googleapi.Error
	assert.NotErrorAs(t, got.err, &answered, "no answer came")
	assert.Equal(t, int64(2), messagesTotal(t, service), "the seeded message and the sent one")
}

// [HeldReply.Answer] sends the client the status it is given in place of
// the emulator's reply: the emulator sent the message, and the client
// learns only the status.
func TestHoldAnswer(t *testing.T) {
	e, service, send := startSending(t)
	held := e.Hold(t, http.MethodPost, sendPath)

	result := send()
	held.Answer(t, http.StatusNotFound)

	got := <-result
	var answered *googleapi.Error
	require.ErrorAs(t, got.err, &answered)
	assert.Equal(t, http.StatusNotFound, answered.Code)
	assert.Equal(t, int64(2), messagesTotal(t, service), "the seeded message and the sent one")
}

// [HeldReply.Refuse] sends the client Gmail's error with the status and
// reason it is given in place of the emulator's reply: the emulator sent
// the message, and the client learns only the error.
func TestHoldRefuse(t *testing.T) {
	// Given a send whose reply is held.
	e, service, send := startSending(t)
	held := e.Hold(t, http.MethodPost, sendPath)
	result := send()

	// When the test refuses it with a status and a reason.
	held.Refuse(t, http.StatusForbidden, "dailyLimitExceeded")

	// Then the client decodes both, and the message was sent.
	got := <-result
	var answered *googleapi.Error
	require.ErrorAs(t, got.err, &answered)
	assert.Equal(t, http.StatusForbidden, answered.Code)
	require.Len(t, answered.Errors, 1)
	assert.Equal(t, "dailyLimitExceeded", answered.Errors[0].Reason)
	assert.Equal(t, "application/json", answered.Header.Get("Content-Type"))
	assert.Equal(t, int64(2), messagesTotal(t, service), "the seeded message and the sent one")
}

// A reply still held when the test ends is dropped.
func TestHoldTestEnd(t *testing.T) {
	e, _, send := startSending(t)
	var result <-chan sendResult

	t.Run("held", func(t *testing.T) {
		held := e.Hold(t, http.MethodPost, sendPath)
		result = send()
		held.Accepted(t)
	})

	got := <-result
	require.Error(t, got.err)
}
