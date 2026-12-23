package google

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/provider"
	"amplop/internal/mail/provider/google/googleemulator"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// alexMailbox is the seeded mailbox the sync tests read.
const alexMailbox = "alex@example.com"

// startMailbox starts an emulator whose alex@example.com has labels and
// messages, and returns a client pointed at it with an access token for
// alex. Retries wait nothing.
func startMailbox(t *testing.T, labels []googleemulator.Label, messages []googleemulator.Message) (*Client, connectedaccount.AccessToken) {
	t.Helper()
	e := googleemulator.Start(t, googleemulator.Seed{
		Users:    []googleemulator.User{{Email: alexMailbox, Name: "Alex Rivera", UID: alexSubject}},
		Clients:  []googleemulator.Client{{ID: testClientID, Secret: testSecret, RedirectURIs: []string{testRedirect}}},
		Labels:   labels,
		Messages: messages,
	})
	client := New(Settings{ClientID: testClientID, ClientSecret: sensitive.NewText(testSecret), RedirectURL: testRedirect, BaseURL: e.BaseURL}, microtime.Now)
	client.pause = (&pauses{}).record
	code, verifier := consent(t, e, client, alexMailbox)
	grant, err := client.Exchange(t.Context(), code, verifier)
	require.NoError(t, err)
	return client, grant.AccessToken
}

// Gmail's labels are mailboxes, system ones with their roles, except the
// two that are flags.
func TestMailboxes(t *testing.T) {
	client, token := startMailbox(t, []googleemulator.Label{{ID: "Label_receipts", Mailbox: alexMailbox, Name: "Receipts/2026"}}, nil)

	mailboxes, err := client.Mailboxes(t.Context(), token)

	require.NoError(t, err)
	byID := make(map[string]mailsync.Mailbox)
	for _, mailbox := range mailboxes {
		byID[mailbox.ProviderID] = mailbox
	}
	assert.Equal(t, mailsync.Mailbox{ProviderID: "INBOX", Name: "INBOX", Role: mailsync.RoleInbox, MadeBy: mailsync.MadeByProvider}, byID["INBOX"])
	assert.Equal(t, mailsync.RoleSent, byID["SENT"].Role)
	assert.Equal(t, mailsync.RoleDrafts, byID["DRAFT"].Role)
	assert.Equal(t, mailsync.RoleJunk, byID["SPAM"].Role)
	assert.Equal(t, mailsync.RoleTrash, byID["TRASH"].Role)
	assert.Equal(t, mailsync.RoleImportant, byID["IMPORTANT"].Role)
	assert.Equal(t, mailsync.Mailbox{ProviderID: "CATEGORY_SOCIAL", Name: "CATEGORY_SOCIAL", MadeBy: mailsync.MadeByProvider}, byID["CATEGORY_SOCIAL"], "Gmail's own label is no member's")
	assert.Equal(t, mailsync.Mailbox{ProviderID: "Label_receipts", Name: "Receipts/2026", MadeBy: mailsync.MadeByMember}, byID["Label_receipts"], "the member's label")
	assert.NotContains(t, byID, "UNREAD")
	assert.NotContains(t, byID, "STARRED")
}

// TestNest checks [nest] gives a label nested by name its parent and its
// own name: under the longest name of the labels that leads its name, else
// at the top, whole.
func TestNest(t *testing.T) {
	label := func(id, name string) mailsync.Mailbox {
		return mailsync.Mailbox{ProviderID: id, Name: name, MadeBy: mailsync.MadeByMember}
	}
	mailboxes := []mailsync.Mailbox{
		{ProviderID: "INBOX", Name: "INBOX", Role: mailsync.RoleInbox, MadeBy: mailsync.MadeByProvider},
		label("work", "Work"),
		label("projects", "Work/Projects"),
		label("q4", "Work/Projects/2026/Q4"),
		label("bills", "Home/Bills"),
		label("trailing", "Work/"),
		// Gmail's own labels are no parents: the member never sees them.
		{ProviderID: "CATEGORY_SOCIAL", Name: "CATEGORY_SOCIAL", MadeBy: mailsync.MadeByProvider},
		label("social", "CATEGORY_SOCIAL/Friends"),
		// Nor do they nest, whatever their name.
		{ProviderID: "auto", Name: "Work/Auto", MadeBy: mailsync.MadeByProvider},
	}

	nest(mailboxes)

	assert.Equal(t, []mailsync.Mailbox{
		{ProviderID: "INBOX", Name: "INBOX", Role: mailsync.RoleInbox, MadeBy: mailsync.MadeByProvider},
		label("work", "Work"),
		{ProviderID: "projects", Name: "Projects", ProviderParentID: "work", MadeBy: mailsync.MadeByMember},
		{ProviderID: "q4", Name: "2026/Q4", ProviderParentID: "projects", MadeBy: mailsync.MadeByMember},
		label("bills", "Home/Bills"),
		// Nothing follows the separator, so it is no child of Work.
		label("trailing", "Work/"),
		{ProviderID: "CATEGORY_SOCIAL", Name: "CATEGORY_SOCIAL", MadeBy: mailsync.MadeByProvider},
		label("social", "CATEGORY_SOCIAL/Friends"),
		{ProviderID: "auto", Name: "Work/Auto", MadeBy: mailsync.MadeByProvider},
	}, mailboxes)
}

// A refusal keeps only its status and reason, and one of the access token
// is named. The answer is the one Gmail's "Resolve errors" guide shows
// under "401 errors".
func TestMailboxesRefused(t *testing.T) {
	client, _ := stubGmail(t, func(w http.ResponseWriter, _ *http.Request) {
		gmailError(w, http.StatusUnauthorized, "Invalid Credentials", "authError")
	})

	_, err := client.Mailboxes(t.Context(), stubToken)

	require.ErrorIs(t, err, provider.ErrAccessTokenRefused)
	assert.Contains(t, err.Error(), "401")
	assert.NotContains(t, err.Error(), "Invalid Credentials")
	assert.Contains(t, err.Error(), "authError")
}
