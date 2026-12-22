package mailapi

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/provider/google"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// gmailOffered returns connected accounts with a Google client that has
// credentials and calls no one, for a test of operations that answer only
// while Gmail is offered.
func gmailOffered() *connectedaccount.Service {
	client := google.New(google.Settings{ClientID: "test-client", ClientSecret: sensitive.NewText("test-secret")}, microtime.Now)
	return connectedaccount.New(nil, nil, client, microtime.Now)
}

// TestGoogleCallbackURL: Google's client registers the callback under the
// public URL, at the path the setup guide names.
func TestGoogleCallbackURL(t *testing.T) {
	public, err := url.Parse("https://mail.example.com")
	require.NoError(t, err)

	assert.Equal(t, "https://mail.example.com/api/v0/connected-accounts/google/callback", GoogleCallbackURL(public))
}
