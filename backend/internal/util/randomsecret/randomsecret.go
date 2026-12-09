// Package randomsecret makes the random secrets amplop hands out, e.g. in a
// session cookie or an emailed link, and the hashes it saves instead of them.
// TOTP secrets are not these: amplop must read them back, so it encrypts them.
//
// DESIGN: Every secret has the same format. What one authorizes depends only on
// the table its hash is saved in.
package randomsecret

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"

	"amplop/internal/util/sensitive"
)

// size is the number of random bytes: 256 bits cannot be guessed.
const size = 32

// errMalformed means text is not a secret [New] could have made.
var errMalformed = errors.New("malformed secret")

// New returns a random secret, encoded as unpadded URL-safe base64 and held
// as a [sensitive.Text], and the SHA-256 hash to save in its place.
func New() (sensitive.Text, [sha256.Size]byte) {
	raw := make([]byte, size)
	rand.Read(raw)
	return sensitive.NewText(base64.RawURLEncoding.EncodeToString(raw)), sha256.Sum256(raw)
}

// Hash returns the SHA-256 hash of the bytes secret encodes, the key its
// saved row is found by. It returns an error when secret is not 32 bytes in
// unpadded URL-safe base64, as [New] makes them.
func Hash(secret sensitive.Text) ([sha256.Size]byte, error) {
	text := secret.Reveal()
	if len(text) != base64.RawURLEncoding.EncodedLen(size) {
		return [sha256.Size]byte{}, errMalformed
	}

	// Even strict base64 ignores line breaks, so text of the right length can
	// decode short.
	raw, err := base64.RawURLEncoding.Strict().DecodeString(text)
	if err != nil || len(raw) != size {
		return [sha256.Size]byte{}, errMalformed
	}
	return sha256.Sum256(raw), nil
}
