package totp

import (
	"encoding/base32"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewEnrollment(t *testing.T) {
	first, err := newEnrollment("alice+mail@example.com")
	require.NoError(t, err)
	second, err := newEnrollment("alice+mail@example.com")
	require.NoError(t, err)
	assert.NotEqual(t, first.secret, second.secret)

	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(first.secret.Reveal())
	require.NoError(t, err)
	assert.Len(t, raw, 20)
	uri, err := url.Parse(first.uri.Reveal())
	require.NoError(t, err)
	assert.Equal(t, "otpauth", uri.Scheme)
	assert.Equal(t, "totp", uri.Host)
	assert.Equal(t, "/amplop:alice+mail@example.com", uri.Path)
	query := uri.Query()
	assert.Equal(t, first.secret.Reveal(), query.Get("secret"))
	assert.Equal(t, "amplop", query.Get("issuer"))
	assert.Equal(t, "SHA1", query.Get("algorithm"))
	assert.Equal(t, "6", query.Get("digits"))
	assert.Equal(t, "30", query.Get("period"))
}

func TestNewEnrollmentNoEmail(t *testing.T) {
	value, err := newEnrollment("")
	require.Error(t, err)
	assert.Empty(t, value)
}
