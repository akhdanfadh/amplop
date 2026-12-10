package setup

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/identity/account"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// Setup refuses a password that breaks the rule before it reserves an
// attempt or reads storage: with neither a throttle nor storage, any later
// step would fail some other way. The HTTP schema refuses such a password
// first, so no server test reaches this; the email's order is held by
// TestSetupRefused.
func TestSetupChecksInputFirst(t *testing.T) {
	service := New(nil, nil, nil, sensitive.NewText("a-setup-token-of-at-least-32-characters"), microtime.Now)

	_, _, err := service.Setup(t.Context(), Input{Email: "admin@example.com", Password: sensitive.NewText("too short")})

	assert.Equal(t, account.ErrPasswordInvalid, err)
}
