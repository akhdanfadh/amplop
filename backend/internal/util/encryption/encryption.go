// Package encryption protects stored secrets with a rotating AES-256-GCM key list.
package encryption

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"amplop/internal/util/sensitive"
)

const (
	keySize = 32
	// keyIDSize is how many bytes of a key's hash are its ID: enough that
	// two of a server's few keys never share one by chance.
	keyIDSize = 8
)

var (
	errKeys   = errors.New("it must be a comma-separated list of different keys, each made with: openssl rand -base64 32")
	errKeyIDs = fmt.Errorf("it must be a comma-separated list of key IDs, each %d hexadecimal digits as amplop's error shows it, never a key", hex.EncodedLen(keyIDSize))
	errOpen   = errors.New("cannot decrypt stored value")
)

// Keyring keeps the first key active and older keys available for reads.
// It is immutable after construction and safe for concurrent use.
type Keyring struct {
	ids  []string // in the list's order; the first key encrypts
	keys map[string]cipher.AEAD
}

// New parses a comma-separated list of different keys, each 32 random bytes
// in standard base64. A key's ID is the start of its hash. It returns an
// error, without key material, for any other text.
func New(value string) (*Keyring, error) {
	ring := &Keyring{keys: make(map[string]cipher.AEAD)}
	for entry := range strings.SplitSeq(value, ",") {
		raw, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(entry))
		if err != nil || len(raw) != keySize {
			return nil, errKeys
		}
		id := keyID(raw)
		// A key listed twice is a rotation that did not happen: whoever made
		// it would believe the old key is out of use.
		if _, exists := ring.keys[id]; exists {
			return nil, errKeys
		}
		block, err := aes.NewCipher(raw)
		if err != nil {
			return nil, errKeys
		}
		aead, err := cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return nil, errKeys
		}
		ring.keys[id] = aead
		ring.ids = append(ring.ids, id)
	}
	return ring, nil
}

// keyID returns the ID of the key raw, which is saved beside each secret the
// key encrypts: the start of the key's SHA-256 hash, in hexadecimal.
//
// DESIGN: An ID made from the key needs nobody to keep it unique. A hash of
// a secret key is safe to show only if the key is random and has at least 128
// bits (RFC 9679, section 7). [New] can check the length but not the
// randomness, so each text that asks for a key gives the command that makes
// one.
func keyID(raw []byte) string {
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:keyIDSize])
}

// Seal encrypts secret under the first key and returns it sealed. Owner
// binds the value to its purpose and owner, e.g. totp:42: [Keyring.Open]
// refuses it under any other. Rotate keys before encrypting 2^32 values
// under any one key.
func (r *Keyring) Seal(secret sensitive.Text, owner string) Sealed {
	return SealedFrom(r.ids[0], r.keys[r.ids[0]].Seal(nil, nil, []byte(secret.Reveal()), []byte(owner)))
}

// Open authenticates owner and the ciphertext before returning the secret
// [Keyring.Seal] encrypted. It returns an error for the zero [Sealed].
func (r *Keyring) Open(sealed Sealed, owner string) (sensitive.Text, error) {
	aead, ok := r.keys[sealed.KeyID()]
	if !ok {
		return sensitive.Text{}, errOpen
	}
	plaintext, err := aead.Open(nil, nil, sealed.Reveal(), []byte(owner))
	if err != nil {
		return sensitive.Text{}, errOpen
	}
	return sensitive.NewText(string(plaintext)), nil
}

// ParseKeyIDs returns the key IDs of value, a comma-separated list, none for
// an empty one. It returns an error, without value, which may hold a key by
// mistake, for any other text.
func ParseKeyIDs(value string) ([]string, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	var ids []string
	for entry := range strings.SplitSeq(value, ",") {
		id := strings.ToLower(strings.TrimSpace(entry))
		raw, err := hex.DecodeString(id)
		if err != nil || len(raw) != keyIDSize {
			return nil, errKeyIDs
		}
		ids = append(ids, id)
	}
	return ids, nil
}
