package identityapi

import (
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/session"
	"amplop/internal/util/access"
	"amplop/internal/util/memberid"
)

func adminSessions() *fakeSessions {
	return &fakeSessions{identity: session.Identity{
		User:   account.User{ID: memberid.From(42), Email: "admin@example.com", Role: account.RoleAdmin},
		Access: access.Admin,
	}}
}

func TestSystemEmailOpenAPI(t *testing.T) {
	doc := document(t, newAPI(discard, Services{}))
	for _, op := range []struct {
		operation *huma.Operation
		id        string
		statuses  []string
	}{
		{doc.Paths["/system-email"].Get, "getSystemEmail", []string{"200", "401", "403", "500", "503"}},
		{doc.Paths["/system-email"].Put, "saveSystemEmail", []string{"200", "400", "401", "403", "408", "413", "415", "422", "500", "503"}},
		{doc.Paths["/system-email/test-message"].Post, "sendSystemEmailTestMessage", []string{"200", "400", "401", "403", "408", "409", "413", "415", "422", "500", "503"}},
	} {
		operation := op.operation
		require.NotNil(t, operation, op.id)
		assert.Equal(t, op.id, operation.OperationID)
		assert.Equal(t, access.Admin, levelOf(doc, operation), op.id)
		var statuses []string
		for status := range operation.Responses {
			statuses = append(statuses, status)
		}
		assert.ElementsMatch(t, op.statuses, statuses, op.id)
	}
	forbidden := examplesAt(doc, doc.Paths["/system-email"].Get, http.StatusForbidden)
	assert.Equal(t, forbiddenProblem(), forbidden["forbidden"])
	assert.Equal(t, totpRequiredProblem(), forbidden["totpRequired"])
	schemas := doc.Components.Schemas.Map()
	require.NotNil(t, schemas["NewSystemEmailSettings"])
	assert.True(t, schemas["NewSystemEmailSettings"].Properties["password"].WriteOnly)
	require.NotNil(t, schemas["SystemEmailSettings"])
	assert.NotContains(t, schemas["SystemEmailSettings"].Properties, "password")
	require.NotNil(t, schemas["SystemEmailTestMessageResult"])
	assert.Equal(t, []string{"status"}, schemas["SystemEmailTestMessageResult"].Required, "reason is only for failures")
}
