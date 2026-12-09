package mailstore

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/util/memberid"
)

func TestConnectFlow(t *testing.T) {
	f := newConnectFlowTest(t, nil)

	account, err := f.consent(t, 0, alexIdentity.Email)
	require.NoError(t, err)

	assert.Equal(t, alexIdentity.Email, account.Email)
	assert.Equal(t, alexIdentity.Subject, account.Subject)
	assert.NotEmpty(t, f.storedToken(t, f.member, account.ID))
	assert.Equal(t, int64(0), countConnectStates(t, f.conn))
}

func TestConnectFlowReconnect(t *testing.T) {
	f := newConnectFlowTest(t, nil)
	account, err := f.consent(t, 0, alexIdentity.Email)
	require.NoError(t, err)
	before := f.storedToken(t, f.member, account.ID)

	reconnected, err := f.consent(t, account.ID, alexIdentity.Email)
	require.NoError(t, err)

	assert.Equal(t, account.ID, reconnected.ID)
	assert.NotEqual(t, before, f.storedToken(t, f.member, account.ID), "the new refresh token replaces the old")
}

func TestConnectFlowReconnectDifferentAccount(t *testing.T) {
	f := newConnectFlowTest(t, nil)
	account, err := f.consent(t, 0, alexIdentity.Email)
	require.NoError(t, err)
	before := f.storedToken(t, f.member, account.ID)

	_, err = f.consent(t, account.ID, blairIdentity.Email)

	require.ErrorIs(t, err, connectedaccount.ErrDifferentAccount)
	assert.Equal(t, before, f.storedToken(t, f.member, account.ID))
}

func TestConnectFlowAlreadyConnected(t *testing.T) {
	f := newConnectFlowTest(t, nil)
	_, err := f.consent(t, 0, alexIdentity.Email)
	require.NoError(t, err)

	_, err = f.consent(t, 0, alexIdentity.Email)

	require.ErrorIs(t, err, connectedaccount.ErrAlreadyConnected)
	assert.Equal(t, int64(1), f.countConnectedAccounts(t))
}

// The emulator's page cannot decline, so the redirect Google sends then is
// given directly.
func TestConnectFlowCancelled(t *testing.T) {
	f := newConnectFlowTest(t, nil)
	page, err := f.connections.Start(t.Context(), memberid.From(f.member), f.session, 0)
	require.NoError(t, err)
	consentURL, err := url.Parse(page)
	require.NoError(t, err)
	state := consentURL.Query().Get("state")

	_, err = f.connections.Finish(t.Context(), memberid.From(f.member), f.session, connectedaccount.Callback{State: state, Error: "access_denied"})

	require.ErrorIs(t, err, connectedaccount.ErrCancelled)
	assert.Equal(t, int64(0), countConnectStates(t, f.conn))
}

// A job's token reaches the connected mailbox.
func TestConnectFlowToken(t *testing.T) {
	f := newConnectFlowTest(t, nil)
	account, err := f.consent(t, 0, alexIdentity.Email)
	require.NoError(t, err)

	token, err := f.access.Token(t.Context(), account.ID)
	require.NoError(t, err)

	profile, err := f.google.Profile(t.Context(), token)
	require.NoError(t, err)
	assert.Equal(t, alexIdentity.Email, profile.Email)
}

func TestConnectFlowTokenRevoked(t *testing.T) {
	// Given a connected account whose member removed amplop's access at
	// Google.
	f := newConnectFlowTest(t, nil)
	account, err := f.consent(t, 0, alexIdentity.Email)
	require.NoError(t, err)
	f.emulator.Revoke(t, f.storedToken(t, f.member, account.ID))

	// When a job asks for a token.
	_, err = f.access.Token(t.Context(), account.ID)

	// Then the account needs reconnecting, and reconnecting mends it.
	require.ErrorIs(t, err, connectedaccount.ErrNeedsReconnect)
	accounts, err := f.accounts.List(t.Context(), memberid.From(f.member))
	require.NoError(t, err)
	assert.NotNil(t, accounts[0].NeedsReconnectSince)
	_, err = f.consent(t, account.ID, alexIdentity.Email)
	require.NoError(t, err)
	_, err = f.access.Token(t.Context(), account.ID)
	require.NoError(t, err)
}
