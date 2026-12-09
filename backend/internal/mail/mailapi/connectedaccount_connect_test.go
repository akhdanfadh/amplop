package mailapi

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/mail/connectedaccount"
)

// The outcomes the Google emulator cannot play, as its consent page grants
// every permission and every account has Gmail. The server tests hold the
// others.
func TestCallbackOutcome(t *testing.T) {
	cases := []struct {
		err  error
		want connectOutcome
	}{
		{connectedaccount.ErrGmailNotGranted, outcomeGmailNotGranted},
		{connectedaccount.ErrNoGmail, outcomeNoGmail},
	}

	for _, tc := range cases {
		assert.Equal(t, tc.want, callbackOutcome(tc.err), tc.err.Error())
	}
}
