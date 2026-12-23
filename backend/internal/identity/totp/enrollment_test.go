package totp

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/memberid"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

func TestVerifyWaiting(t *testing.T) {
	now := time.Unix(59, 0)
	token, hash := randomsecret.New()
	other, _ := randomsecret.New()
	waiting := &Waiting{TokenHash: hash, ExpiresAt: now.Add(time.Second)}

	require.NoError(t, VerifyWaiting(waiting, token, now))
	require.ErrorIs(t, VerifyWaiting(waiting, other, now), ErrNotWaiting)
	require.ErrorIs(t, VerifyWaiting(waiting, sensitive.NewText("malformed"), now), ErrNotWaiting)
	require.ErrorIs(t, VerifyWaiting(waiting, token, now.Add(time.Second)), ErrNotWaiting, "expiry is exclusive")
	require.ErrorIs(t, VerifyWaiting(nil, token, now), ErrNotWaiting)
}

// The label is part of every saved secret's encryption: a changed one
// opens no secret saved before it.
func TestSecretOwner(t *testing.T) {
	assert.Equal(t, "totp:42", secretOwner(memberid.From(42)))
}
