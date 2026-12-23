package mailapi

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGoogleCallbackURL: Google's client registers the callback under the
// public URL, at the path the setup guide names.
func TestGoogleCallbackURL(t *testing.T) {
	public, err := url.Parse("https://mail.example.com")
	require.NoError(t, err)

	assert.Equal(t, "https://mail.example.com/api/v0/connected-accounts/google/callback", GoogleCallbackURL(public))
}
