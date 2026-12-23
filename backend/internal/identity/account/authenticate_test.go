package account

import (
	"strings"
	"testing"

	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/sensitive"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDummyPasswordHash(t *testing.T) {
	// What an unknown email is checked against must keep pace with the work
	// settings used for new passwords.
	unknownHash := New(nil, nil).unknownHash
	dummy := strings.Split(unknownHash.Reveal(), "$")
	current := strings.Split(hashPassword(t, "amplop dummy password").Reveal(), "$")
	require.Len(t, dummy, 6)
	require.Len(t, current, 6)
	assert.Equal(t, current[:4], dummy[:4])
	assert.Len(t, dummy[4], len(current[4]))
	assert.Len(t, dummy[5], len(current[5]))

	match, err := unknownHash.Verify(t.Context(), passwordhash.NewBudget(0), sensitive.NewText("amplop dummy password"))
	require.NoError(t, err)
	assert.True(t, match)
}

// hashPassword returns password's Argon2id hash, failing the test on an
// error.
func hashPassword(t *testing.T, password string) passwordhash.Hash {
	t.Helper()
	hash, err := passwordhash.New(t.Context(), passwordhash.NewBudget(0), sensitive.NewText(password))
	require.NoError(t, err)
	return hash
}
