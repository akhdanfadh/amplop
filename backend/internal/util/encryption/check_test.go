package encryption_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/encryption"
	"amplop/internal/util/sensitive"
)

// A check lists the keys in the list's order, one that opened nothing
// included, then each other key in the order its secrets come, and counts
// each kind in the order it first comes.
func TestCheckOrder(t *testing.T) {
	// Given secrets under two keys that are not in the list, and under the
	// second of the two that are.
	sealed := func(seed byte, kind string) encryption.StoredSecret {
		ring, err := encryption.New(key(seed))
		require.NoError(t, err)
		return encryption.StoredSecret{Kind: kind, Owner: "totp:42", Sealed: ring.Seal(sensitive.NewText("secret"), "totp:42")}
	}
	third, fourth := sealed(3, "tokens"), sealed(4, "tokens")
	stored := []encryption.StoredSecret{fourth, sealed(1, "tokens"), third, sealed(1, "passwords"), sealed(1, "tokens"), sealed(4, "tokens")}
	ring, err := encryption.New(key(2) + "," + key(1))
	require.NoError(t, err)

	// When
	checks := ring.Check(stored)

	// Then
	type found struct {
		keyID            string
		position         int
		opened, unopened string
	}
	got := make([]found, len(checks))
	for i, c := range checks {
		got[i] = found{c.KeyID, c.ListPosition, c.Opened.String(), c.Unopened.String()}
	}
	assert.Equal(t, []found{
		{keyID2, 1, "none", "none"},
		{keyID1, 2, "tokens: 2, passwords: 1", "none"},
		{fourth.Sealed.KeyID(), 0, "none", "tokens: 2"},
		{third.Sealed.KeyID(), 0, "none", "tokens: 1"},
	}, got)
}
