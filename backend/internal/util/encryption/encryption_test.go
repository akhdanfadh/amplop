package encryption_test

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/encryption"
	"amplop/internal/util/sensitive"
)

// The IDs of the keys key(1) and key(2). keyID1 is what the README's command
// prints for key(1).
const (
	keyID1 = "72cd6e8422c407fb"
	keyID2 = "75877bb41d393b5f"
)

func key(seed byte) string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{seed}, 32))
}

func TestSealOpen(t *testing.T) {
	ring, err := encryption.New(key(1))
	require.NoError(t, err)
	plaintext := "authenticator secret"
	sealed := ring.Seal(sensitive.NewText(plaintext), "totp:42")
	assert.Equal(t, keyID1, sealed.KeyID())
	assert.NotContains(t, string(sealed.Reveal()), plaintext)
	opened, err := ring.Open(sealed, "totp:42")
	require.NoError(t, err)
	assert.Equal(t, plaintext, opened.Reveal())
	second := ring.Seal(sensitive.NewText(plaintext), "totp:42")
	assert.False(t, sealed.Equal(second), "each encryption needs a fresh nonce")
}

func TestOpenRejectsChanges(t *testing.T) {
	ring, err := encryption.New(key(1) + "," + key(2))
	require.NoError(t, err)
	sealed := ring.Seal(sensitive.NewText("secret"), "totp:42")
	id, ciphertext := sealed.KeyID(), sealed.Reveal()
	damaged := bytes.Clone(ciphertext)
	damaged[len(damaged)-1] ^= 1
	for _, c := range []struct {
		name, owner string
		sealed      encryption.Sealed
	}{
		{"owner", "totp:43", sealed},
		{"key", "totp:42", encryption.SealedFrom(keyID2, ciphertext)},
		{"unknown key", "totp:42", encryption.SealedFrom("3", ciphertext)},
		{"tampered", "totp:42", encryption.SealedFrom(id, damaged)},
		{"empty", "totp:42", encryption.SealedFrom(id, nil)},
		{"truncated", "totp:42", encryption.SealedFrom(id, ciphertext[:10])},
		{"none", "totp:42", encryption.Sealed{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			opened, err := ring.Open(c.sealed, c.owner)
			require.Error(t, err)
			assert.True(t, opened.IsZero())
			assert.NotContains(t, err.Error(), "secret")
		})
	}
}

func TestKeyRotation(t *testing.T) {
	old, err := encryption.New(key(1))
	require.NoError(t, err)
	sealed := old.Seal(sensitive.NewText("secret"), "totp:42")
	rotated, err := encryption.New(key(2) + " , " + key(1))
	require.NoError(t, err)
	opened, err := rotated.Open(sealed, "totp:42")
	require.NoError(t, err)
	assert.Equal(t, "secret", opened.Reveal())
	assert.Equal(t, keyID2, rotated.Seal(opened, "totp:42").KeyID())
}

func TestInvalidKeys(t *testing.T) {
	for _, value := range []string{"", " ", "invalid-key", base64.StdEncoding.EncodeToString(make([]byte, 16)), "1:" + key(1), key(1) + "," + key(1), key(1) + ","} {
		t.Run(value, func(t *testing.T) {
			ring, err := encryption.New(value)
			require.Error(t, err)
			assert.Nil(t, ring)
			assert.NotContains(t, err.Error(), key(1))
			assert.NotContains(t, err.Error(), "invalid-key")
		})
	}
}
