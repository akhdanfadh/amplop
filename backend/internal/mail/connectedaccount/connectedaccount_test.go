package connectedaccount

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/memberid"
)

// The actions offered are the ones the services accept: an unreadable token
// still syncs but can't send or change mail, and a provider without a client refuses
// sync, send, and reconnect.
func TestAccountAllowedActions(t *testing.T) {
	refused := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name    string
		account Account
		offered bool
		want    []Action
	}{
		{name: "usable", account: Account{Status: StatusUsable}, offered: true, want: []Action{ActionSync, ActionSend, ActionChangeMail, ActionReconnect, ActionRename, ActionDisconnect}},
		{name: "token unreadable", account: Account{Status: StatusTokenUnreadable}, offered: true, want: []Action{ActionSync, ActionReconnect, ActionRename, ActionDisconnect}},
		{name: "needs reconnect", account: Account{Status: StatusNeedsReconnect, NeedsReconnectSince: &refused}, offered: true, want: []Action{ActionReconnect, ActionRename, ActionDisconnect}},
		{name: "provider not offered", account: Account{Status: StatusUsable}, offered: false, want: []Action{ActionRename, ActionDisconnect}},
		{name: "needs reconnect, not offered", account: Account{Status: StatusNeedsReconnect, NeedsReconnectSince: &refused}, offered: false, want: []Action{ActionRename, ActionDisconnect}},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, c.account.AllowedActions(c.offered))
		})
	}
}

// A refresh token is sealed under these bytes: one changed byte makes
// every stored token unreadable.
func TestTokenOwner(t *testing.T) {
	assert.Equal(t, "connected-account:7:42:google-refresh-token", tokenOwner(memberid.From(7), 42))
}

func TestParseNameLength(t *testing.T) {
	name, err := parseName(strings.Repeat("é", MaxNameLength))

	require.NoError(t, err, "the limit counts characters, not bytes")
	assert.Equal(t, strings.Repeat("é", MaxNameLength), name)
}
