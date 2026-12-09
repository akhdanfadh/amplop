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
		{"usable", Account{Status: StatusUsable}, true, []Action{ActionSync, ActionSend, ActionChangeMail, ActionReconnect, ActionRename, ActionDisconnect}},
		{"token unreadable", Account{Status: StatusTokenUnreadable}, true, []Action{ActionSync, ActionReconnect, ActionRename, ActionDisconnect}},
		{"needs reconnect", Account{Status: StatusNeedsReconnect, NeedsReconnectSince: &refused}, true, []Action{ActionReconnect, ActionRename, ActionDisconnect}},
		{"provider not offered", Account{Status: StatusUsable}, false, []Action{ActionRename, ActionDisconnect}},
		{"needs reconnect, not offered", Account{Status: StatusNeedsReconnect, NeedsReconnectSince: &refused}, false, []Action{ActionRename, ActionDisconnect}},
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
