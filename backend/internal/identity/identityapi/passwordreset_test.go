package identityapi

import (
	"maps"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/access"
)

// Keep the HTTP contract's literal tags tied to the password rule.
func TestRedeemPasswordResetLinkPasswordRule(t *testing.T) {
	field, ok := reflect.TypeFor[newPasswordFromLink]().FieldByName("Password")
	require.True(t, ok)
	assert.Equal(t, strconv.Itoa(account.PasswordMinLength), field.Tag.Get("minLength"))
	assert.Equal(t, strconv.Itoa(account.PasswordMaxLength), field.Tag.Get("maxLength"))
}

// A password the service refuses is the same field error as the contract's
// own refusal. The contract's limits equal the rule
// ([TestRedeemPasswordResetLinkPasswordRule]), so no request reaches this;
// the service checks again for any other caller.
func TestPasswordResetCompletePasswordProblem(t *testing.T) {
	assert.Equal(t, invalidPasswordProblem("body.password"), passwordResetCompleteProblem(account.ErrPasswordInvalid))
}

func TestPasswordResetOpenAPI(t *testing.T) {
	doc := document(t, newAPI(discard, Services{}))

	for _, c := range []struct {
		path     string
		id       string
		statuses []string
	}{
		{passwordResetLinksPath, "requestPasswordResetLink", []string{"202", "400", "403", "408", "413", "415", "422", "429", "500", "503"}},
		{passwordResetRedeemPath, "redeemPasswordResetLink", []string{"200", "400", "403", "404", "408", "413", "415", "422", "429", "500", "503"}},
	} {
		item := doc.Paths[c.path]
		require.NotNil(t, item, c.path)
		operation := item.Post
		require.NotNil(t, operation, c.id)
		assert.Equal(t, c.id, operation.OperationID)
		assert.Equal(t, access.Public, levelOf(doc, operation), c.id)
		assert.Empty(t, operation.Security, c.id)
		assert.ElementsMatch(t, c.statuses, slices.Collect(maps.Keys(operation.Responses)), c.id)
	}
	// A 202 has a body, which the web's transport needs.
	accepted := doc.Paths[passwordResetLinksPath].Post.Responses["202"]
	require.NotNil(t, accepted.Content["application/json"])
	assert.True(t, doc.Components.Schemas.Map()["NewPasswordFromLink"].Properties["secret"].WriteOnly)
	assert.Contains(t, doc.Paths[passwordResetRedeemPath].Post.Responses["422"].Content[httpapi.ProblemContentType].Examples, "emailMismatch")
}
