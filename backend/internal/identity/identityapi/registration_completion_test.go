package identityapi

import (
	"reflect"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
)

// Keep the HTTP contract's literal tags tied to the password rule.
func TestRegistrationCompletionPasswordRule(t *testing.T) {
	field, ok := reflect.TypeFor[newMember]().FieldByName("Password")
	require.True(t, ok)
	assert.Equal(t, strconv.Itoa(account.PasswordMinLength), field.Tag.Get("minLength"))
	assert.Equal(t, strconv.Itoa(account.PasswordMaxLength), field.Tag.Get("maxLength"))
}

// A password registration's service refuses is the same field error as the
// contract's own refusal. The contract's limits equal the rule
// ([TestRegistrationCompletionPasswordRule]), so no request reaches this;
// the service checks again for any other caller.
func TestRegistrationCompletionPasswordProblem(t *testing.T) {
	assert.Equal(t, invalidPasswordProblem("body.password"), redeemRegistrationLinkProblem(account.ErrPasswordInvalid))
}
