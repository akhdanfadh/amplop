package mailapi

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/httpapi"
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

// The contract lists every outcome the landing route reads.
func TestConnectOutcomeSchema(t *testing.T) {
	api := httpapi.New(discard, nil, httpapi.Options{})
	Register(api, nil, nil, nil, nil, nil, nil, nil, discard)
	doc, err := api.OpenAPI()
	require.NoError(t, err)

	assert.Contains(t, string(doc), `"ConnectOutcome"`)
	for _, outcome := range connectOutcomes {
		assert.Contains(t, string(doc), `"`+string(outcome)+`"`)
	}
}
