package apitests

import (
	"net/http"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/outgoingmessage"
	"amplop/internal/server/servertest"
)

// setStatus saves status, and failure unless empty, as message id's, as a
// send's steps would have.
func setStatus(t *testing.T, deployment *servertest.Deployment, id uuid.UUID, status, failure string) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(), `UPDATE outgoing_messages SET status = $2, failure = NULLIF($3, ''),
		sent_at = CASE WHEN $2 = 'sent' THEN now() END,
		provider_message_id = CASE WHEN $2 = 'sent' THEN 'gmail-' || id END,
		provider_thread_id = CASE WHEN $2 = 'sent' THEN 'thread-' || id END
		WHERE id = $1`, id, status, failure)
	require.NoError(t, err)
}

// The list holds the member's own messages, newest first, without their
// bodies, each with what the member can ask of it now, and none of another
// member's.
func TestOutgoingMessageList(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member, admin := deployment.Member(t), deployment.Admin(t)
	account := connectGmail(t, deployment, api, member)
	require.Equal(t, "connected", connectAs(t, deployment, api, admin, connectedAccountsPath+"/google", "blair@example.com"))
	older := sendMessage(t, api, member, account, "Older")
	deployment.Clock.Advance(time.Minute)
	newer := sendMessage(t, api, member, account, "Newer")
	sendMessage(t, api, admin, listAccounts(t, api, admin)[0].ID, "Theirs")
	setStatus(t, deployment, older, "failed", "refused")

	listed := listOutgoing(t, api, member)

	require.Len(t, listed, 2)
	assert.Equal(t, []uuid.UUID{newer, older}, []uuid.UUID{listed[0].ID, listed[1].ID})
	for _, message := range listed {
		assert.Empty(t, message.Body)
		assert.Equal(t, []string{"blair@example.com"}, message.To)
	}
	assert.Empty(t, listed[0].AllowedActions, "waiting")
	assert.Equal(t, []string{"send-again", "dismiss"}, listed[1].AllowedActions)
}

// The list holds at most [outgoingmessage.MaxListed] messages, the number
// its contract describes.
func TestOutgoingMessageListCapped(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	first := sendMessage(t, api, member, account, "Copied")
	// The rest are copies of the first, saved by SQL: sending each would
	// meet the send limit first.
	_, err := deployment.DB.Exec(t.Context(), `INSERT INTO outgoing_messages (connected_account_id, from_address,
		to_addresses, cc_addresses, bcc_addresses, subject, body, amplop_message_id, created_at)
		SELECT connected_account_id, from_address, to_addresses, cc_addresses, bcc_addresses, subject, body,
			'<' || gen_random_uuid() || '@example.com>', created_at
		FROM outgoing_messages, generate_series(1, $2) WHERE id = $1`, first, outgoingmessage.MaxListed)
	require.NoError(t, err)

	listed := listOutgoing(t, api, member)

	assert.Len(t, listed, outgoingmessage.MaxListed)
}

// A member reads their message with its body; another member's, or one
// that does not exist, answers 404 outgoing-message-not-found.
func TestOutgoingMessageRead(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member, admin := deployment.Member(t), deployment.Admin(t)
	account := connectGmail(t, deployment, api, member)
	id := sendMessage(t, api, member, account, "Mine")

	read := readOutgoing(t, api, member, id)
	theirStatus, theirs := sendJSON(t, admin, http.MethodGet, api.URL.JoinPath(outgoingMessagesPath, id.String()).String(), "")
	missingStatus, missing := sendJSON(t, member, http.MethodGet, api.URL.JoinPath(outgoingMessagesPath, uuid.New().String()).String(), "")

	assert.Equal(t, "Mine", read.Subject)
	assert.Equal(t, "Hi Blair", read.Body)
	for name, refused := range map[string][]byte{"another member's": theirs, "none": missing} {
		problem, _ := problemOf(t, refused)
		assert.Equal(t, "/api/v0/problems/outgoing-message-not-found", problem, name)
	}
	assert.Equal(t, http.StatusNotFound, theirStatus)
	assert.Equal(t, http.StatusNotFound, missingStatus)
}

// Once Gmail is no longer set up, a failed message offers only dismiss,
// which still works, and its account offers only what needs no Google
// client.
func TestOutgoingMessageWithoutGmail(t *testing.T) {
	t.Parallel()

	// Given a member's failed message, saved while Gmail was set up.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	id := sendMessage(t, api, member, account, "Failed")
	setStatus(t, deployment, id, "failed", "refused")
	api.Stop(t)

	// When amplop starts again without Google's settings.
	withoutGmail := map[string]string{"AMPLOP_GOOGLE_CLIENT_ID": "", "AMPLOP_GOOGLE_CLIENT_SECRET": "", "AMPLOP_GOOGLE_BASE_URL": ""}
	bare := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All, Settings: withoutGmail})
	listed := listOutgoing(t, bare, member)
	accounts := listAccounts(t, bare, member)
	status, raw := sendJSON(t, member, http.MethodPost, bare.URL.JoinPath(outgoingMessagesPath, id.String(), "dismiss").String(), "")

	// Then the message lists no Send again, and is dismissed.
	require.Len(t, listed, 1)
	assert.Equal(t, []string{"dismiss"}, listed[0].AllowedActions)
	require.Len(t, accounts, 1)
	assert.Equal(t, []string{"rename", "disconnect"}, accounts[0].AllowedActions)
	require.Equal(t, http.StatusOK, status, string(raw))
	dismissed := outgoingOf(t, raw)
	assert.NotNil(t, dismissed.DismissedAt)
	assert.Empty(t, dismissed.AllowedActions)
}
