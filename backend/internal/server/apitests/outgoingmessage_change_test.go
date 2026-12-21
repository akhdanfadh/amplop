package apitests

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/provider/google/googleemulator"
	"amplop/internal/server/servertest"
)

// sendAgainPath is where Send Message Again copies message id.
func sendAgainPath(id uuid.UUID) string {
	return outgoingMessagesPath + "/" + id.String() + "/send-again"
}

// dismissPath is where Dismiss Outgoing Message dismisses message id.
func dismissPath(id uuid.UUID) string {
	return outgoingMessagesPath + "/" + id.String() + "/dismiss"
}

// refusedMessage sends a message with subject from account, which Gmail
// refuses, and returns its ID once it ended failed.
func refusedMessage(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, member *http.Client, account int64, subject string) uuid.UUID {
	t.Helper()
	held := deployment.Gmail.Hold(t, http.MethodPost, sendPostPath)
	id := sendMessage(t, api, member, account, subject)
	held.Answer(t, http.StatusBadRequest)
	deployment.WaitForJobs(t)
	require.Equal(t, "failed", messageStatus(t, api, member, id))
	return id
}

// sentWith returns the messages in Alex's Sent at Gmail whose subject is
// subject.
func sentWith(t *testing.T, deployment *servertest.Deployment, subject string) []sentMail {
	t.Helper()
	var found []sentMail
	for _, message := range sentAt(t, gmailAs(t, deployment, "alex@example.com")) {
		if message.Header.Get("Subject") == subject {
			found = append(found, message)
		}
	}
	return found
}

// A failed message sent again with edits becomes a copy with them, which
// is sent; the original names it and no longer needs the member. The same
// ask, or one without edits, returns that copy and counts nothing more;
// other edits answer 409 sent-again-otherwise.
func TestOutgoingMessageSendAgain(t *testing.T) {
	t.Parallel()
	deployment, api, member, account := sendingDeployment(t)
	original := refusedMessage(t, deployment, api, member, account, "Refused")
	edits := `{"to":["blair@example.com"],"cc":[],"bcc":[],"subject":"Edited","body":"Hi again"}`

	status, raw := sendJSON(t, member, http.MethodPost, api.URL.JoinPath(sendAgainPath(original)).String(), edits)
	require.Equal(t, http.StatusCreated, status, string(raw))
	copied := outgoingOf(t, raw)
	deployment.WaitForJobs(t)
	sameStatus, same := sendJSON(t, member, http.MethodPost, api.URL.JoinPath(sendAgainPath(original)).String(), edits)
	plainStatus, plain := sendJSON(t, member, http.MethodPost, api.URL.JoinPath(sendAgainPath(original)).String(), "")
	otherStatus, other := sendJSON(t, member, http.MethodPost, api.URL.JoinPath(sendAgainPath(original)).String(),
		`{"to":["blair@example.com"],"cc":[],"bcc":[],"subject":"Other","body":"Hi"}`)

	assert.Equal(t, "waiting", copied.Status)
	assert.Equal(t, "Edited", copied.Subject)
	assert.Equal(t, "Hi again", copied.Body)
	assert.NotEqual(t, original, copied.ID)
	assert.Equal(t, "sent", readOutgoing(t, api, member, copied.ID).Status)
	sentOriginal := readOutgoing(t, api, member, original)
	assert.Equal(t, &copied.ID, sentOriginal.SentAgainAs)
	assert.False(t, sentOriginal.Outstanding)
	assert.Equal(t, []string{"send-again"}, sentOriginal.AllowedActions, "it returns its copy")
	assert.Len(t, sentWith(t, deployment, "Edited"), 1)
	require.Equal(t, http.StatusCreated, sameStatus, string(same))
	assert.Equal(t, copied.ID, outgoingOf(t, same).ID)
	require.Equal(t, http.StatusCreated, plainStatus, string(plain))
	assert.Equal(t, copied.ID, outgoingOf(t, plain).ID)
	require.Equal(t, http.StatusConflict, otherStatus, string(other))
	problem, _ := problemOf(t, other)
	assert.Equal(t, "/api/v0/problems/sent-again-otherwise", problem)
	messages, attempts := savedSends(t, deployment)
	assert.Equal(t, int64(2), messages)
	assert.Equal(t, int64(2), attempts, "the original's and the copy's")
}

// A message lists send-again exactly when Send Message Again accepts it,
// for each state: waiting, sending, sent, failed or unknown, and failed
// with its account needing a reconnect while the member's other two are
// usable, so each message reads its own account. Another member's message,
// or none, answers 404, edits that are wrong 422 on their field, and the
// send limit 429.
func TestOutgoingMessageSendAgainRefused(t *testing.T) {
	t.Parallel()
	seed := outgoingSeed
	seed.Users = append(slices.Clone(outgoingSeed.Users), googleemulator.User{Email: "casey@example.com", Name: "Casey"})
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member, admin := deployment.Member(t), deployment.Admin(t)
	// Alex's account sits between two others in the member's list, so a
	// message that read the first or the last account in place of its own
	// shows in the stale case.
	for _, address := range []string{"blair@example.com", "alex@example.com", "casey@example.com"} {
		require.Equal(t, "connected", connectAs(t, deployment, api, member, connectedAccountsPath+"/google", address))
	}
	accounts := listAccounts(t, api, member)
	require.Len(t, accounts, 3)
	require.Equal(t, "alex@example.com", accounts[1].Email)
	account := accounts[1].ID
	sendAgain := func(t *testing.T, client *http.Client, id uuid.UUID, body string) (int, []byte) {
		t.Helper()
		return sendJSON(t, client, http.MethodPost, api.URL.JoinPath(sendAgainPath(id)).String(), body)
	}
	cases := []struct {
		name, status, failure string
		// stale is whether the account needs a reconnect.
		stale bool
		want  int
	}{
		{"waiting", "waiting", "", false, http.StatusConflict},
		{"sending", "sending", "", false, http.StatusConflict},
		{"sent", "sent", "", false, http.StatusConflict},
		{"failed", "failed", "gave-up", false, http.StatusCreated},
		{"unknown", "unknown", "", false, http.StatusCreated},
		{"failed, account needs reconnecting", "failed", "needs-reconnect", true, http.StatusConflict},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			id := sendMessage(t, api, member, account, c.name)
			setStatus(t, deployment, id, c.status, c.failure)
			if c.stale {
				_, err := deployment.DB.Exec(t.Context(), "UPDATE connected_accounts SET needs_reconnect_since = now() WHERE id = $1", account)
				require.NoError(t, err)
				t.Cleanup(func() {
					_, err := deployment.DB.Exec(context.Background(), "UPDATE connected_accounts SET needs_reconnect_since = NULL WHERE id = $1", account)
					assert.NoError(t, err)
				})
			}

			listed := readOutgoing(t, api, member, id).AllowedActions
			status, raw := sendAgain(t, member, id, "")

			require.Equal(t, c.want, status, string(raw))
			assert.Equal(t, status == http.StatusCreated, slices.Contains(listed, "send-again"), "listed %v", listed)
		})
	}
	t.Run("refused", func(t *testing.T) {
		id := sendMessage(t, api, member, account, "Refused")
		setStatus(t, deployment, id, "failed", "refused")

		theirStatus, theirs := sendAgain(t, admin, id, "")
		missingStatus, missing := sendAgain(t, member, uuid.New(), "")
		noRecipientsStatus, noRecipients := sendAgain(t, member, id, `{"to":[],"cc":[],"bcc":[],"subject":"Hi","body":"Hi"}`)
		subjectStatus, subject := sendAgain(t, member, id, `{"to":["blair@example.com"],"cc":[],"bcc":[],"subject":"Hi\u0007","body":"Hi"}`)
		insertAttempts(t, deployment, servertest.MemberEmail, 30, deployment.Clock.Now())
		limitedStatus, limited := sendAgain(t, member, id, "")

		assert.Equal(t, http.StatusNotFound, theirStatus, string(theirs))
		assert.Equal(t, http.StatusNotFound, missingStatus, string(missing))
		for name, problem := range map[string][]byte{"another member's": theirs, "none": missing} {
			got, _ := problemOf(t, problem)
			assert.Equal(t, "/api/v0/problems/outgoing-message-not-found", got, name)
		}
		require.Equal(t, http.StatusUnprocessableEntity, noRecipientsStatus, string(noRecipients))
		_, location := problemOf(t, noRecipients)
		assert.Equal(t, "body.to", location)
		require.Equal(t, http.StatusUnprocessableEntity, subjectStatus, string(subject))
		_, location = problemOf(t, subject)
		assert.Equal(t, "body.subject", location)
		require.Equal(t, http.StatusTooManyRequests, limitedStatus, string(limited))
		problem, _ := problemOf(t, limited)
		assert.Equal(t, "/api/v0/problems/send-throttled", problem)
	})
}

// A reply sent again keeps its subject, its In-Reply-To and References,
// and lands in the answered message's Gmail thread, asked for by its ID: a
// reply that carries no threading headers shows it, as
// [TestOutgoingMessageReply] says. Edits that change the subject of a reply
// that carries them answer 422 on it.
func TestOutgoingMessageSendAgainReply(t *testing.T) {
	t.Parallel()
	deployment, api, member, account := sendingDeployment(t)
	refusedReply := func(providerID string) outgoingMessage {
		t.Helper()
		answered := syncedMessageID(t, deployment, account, providerID)
		held := deployment.Gmail.Hold(t, http.MethodPost, sendPostPath)
		status, raw := postKeyed(t, api, member, repliesPath(answered), uuid.New().String(), replyBody(account))
		require.Equal(t, http.StatusCreated, status, string(raw))
		held.Answer(t, http.StatusBadRequest)
		deployment.WaitForJobs(t)
		return outgoingOf(t, raw)
	}
	threaded := refusedReply("m1")
	unthreaded := refusedReply("m3")

	subjectStatus, subject := sendJSON(t, member, http.MethodPost, api.URL.JoinPath(sendAgainPath(threaded.ID)).String(),
		`{"to":["blair@example.com"],"cc":[],"bcc":[],"subject":"Lunch","body":"Yes"}`)
	copyStatus, copyRaw := sendJSON(t, member, http.MethodPost, api.URL.JoinPath(sendAgainPath(unthreaded.ID)).String(), "")
	require.Equal(t, http.StatusCreated, copyStatus, string(copyRaw))
	copied := outgoingOf(t, copyRaw)
	threadedStatus, threadedRaw := sendJSON(t, member, http.MethodPost, api.URL.JoinPath(sendAgainPath(threaded.ID)).String(), "")
	require.Equal(t, http.StatusCreated, threadedStatus, string(threadedRaw))
	threadedCopy := outgoingOf(t, threadedRaw)
	deployment.WaitForJobs(t)

	require.Equal(t, http.StatusUnprocessableEntity, subjectStatus, string(subject))
	_, location := problemOf(t, subject)
	assert.Equal(t, "body.subject", location)
	assert.Equal(t, "Re: Quoted", copied.Subject)
	assert.Equal(t, "sent", readOutgoing(t, api, member, copied.ID).Status)
	assert.True(t, threadedCopy.Reply)
	assert.Equal(t, "sent", readOutgoing(t, api, member, threadedCopy.ID).Status)
	// Gmail acted on the refused replies too, as the emulator does.
	replies := sentWith(t, deployment, "Re: Quoted")
	require.Len(t, replies, 2)
	for _, sent := range replies {
		assert.Equal(t, "t-quoted", sent.ThreadID)
	}
	threadedReplies := sentWith(t, deployment, "Re: Hello")
	require.Len(t, threadedReplies, 2)
	for _, sent := range threadedReplies {
		assert.Equal(t, "<hello@example.net>", sent.Header.Get("In-Reply-To"))
		assert.Equal(t, "<hello@example.net>", sent.Header.Get("References"))
	}
}

// An unknown message is dismissed at the clock's time, no longer needs the
// member, and can still be sent again; a second dismissal keeps the first
// time.
func TestOutgoingMessageDismiss(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	id := sendMessage(t, api, member, account, "Unknown")
	setStatus(t, deployment, id, "unknown", "")
	dismissAt := api.URL.JoinPath(dismissPath(id)).String()

	status, raw := sendJSON(t, member, http.MethodPost, dismissAt, "")
	require.Equal(t, http.StatusOK, status, string(raw))
	dismissed := outgoingOf(t, raw)
	deployment.Clock.Advance(time.Hour)
	againStatus, again := sendJSON(t, member, http.MethodPost, dismissAt, "")
	copyStatus, copied := sendJSON(t, member, http.MethodPost, api.URL.JoinPath(sendAgainPath(id)).String(), "")

	assert.Equal(t, "unknown", dismissed.Status)
	require.NotNil(t, dismissed.DismissedAt)
	assert.Equal(t, deployment.Clock.Now().Add(-time.Hour), *dismissed.DismissedAt)
	assert.False(t, dismissed.Outstanding)
	assert.Equal(t, []string{"send-again"}, dismissed.AllowedActions)
	require.Equal(t, http.StatusOK, againStatus, string(again))
	assert.Equal(t, dismissed.DismissedAt, outgoingOf(t, again).DismissedAt, "the first time stays")
	assert.Equal(t, http.StatusCreated, copyStatus, string(copied))
}

// A waiting or sent message answers 409 not-dismissible; another member's
// message answers 404.
func TestOutgoingMessageDismissRefused(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member, admin := deployment.Member(t), deployment.Admin(t)
	account := connectGmail(t, deployment, api, member)
	waiting := sendMessage(t, api, member, account, "Waiting")
	sent := sendMessage(t, api, member, account, "Sent")
	setStatus(t, deployment, sent, "sent", "")
	dismiss := func(client *http.Client, id uuid.UUID) (int, []byte) {
		return sendJSON(t, client, http.MethodPost, api.URL.JoinPath(dismissPath(id)).String(), "")
	}

	waitingStatus, waitingRaw := dismiss(member, waiting)
	sentStatus, sentRaw := dismiss(member, sent)
	theirStatus, theirs := dismiss(admin, waiting)

	for name, refused := range map[string][]byte{"waiting": waitingRaw, "sent": sentRaw} {
		problem, _ := problemOf(t, refused)
		assert.Equal(t, "/api/v0/problems/not-dismissible", problem, name)
	}
	assert.Equal(t, http.StatusConflict, waitingStatus)
	assert.Equal(t, http.StatusConflict, sentStatus)
	require.Equal(t, http.StatusNotFound, theirStatus, string(theirs))
	problem, _ := problemOf(t, theirs)
	assert.Equal(t, "/api/v0/problems/outgoing-message-not-found", problem)
	assert.Equal(t, "waiting", messageStatus(t, api, member, waiting))
}
