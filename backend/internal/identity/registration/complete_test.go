package registration

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/identity/account"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// Complete refuses a password that breaks the rule before it looks at the
// link: with no storage, any later step would fail some other way. The
// contract's length check refuses such a password first, so no server test
// reaches this.
func TestRegistrationCompletionChecksPasswordFirst(t *testing.T) {
	// Given a service without storage or mail.
	service := New(nil, nil, nil, nil, nil, microtime.Now, nil)

	// When a completion comes with a password that is too short.
	_, err := service.Complete(t.Context(), CompleteInput{Email: "member@example.com", Password: sensitive.NewText("too short")})

	// Then the password is what it refuses.
	assert.Equal(t, account.ErrPasswordInvalid, err)
}
