package mailapi

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The contract allows a null failure, which every healthy account sends.
func TestAccountSyncSchema(t *testing.T) {
	doc := document(t, newAPI(discard, nil, Services{}))

	failure := doc.Components.Schemas.Map()["AccountSync"].Properties["failure"]

	assert.Equal(t, []any{"provider", "token-unreadable", "internal", nil}, failure.Enum)
}

// The contract lists every action a listed account can allow.
func TestListedAccountSchema(t *testing.T) {
	doc := document(t, newAPI(discard, nil, Services{}))

	actions := doc.Components.Schemas.Map()["ListedAccount"].Properties["allowedActions"]

	assert.Equal(t, []any{"sync", "send", "change-mail", "reconnect", "rename", "disconnect"}, actions.Items.Enum)
}
