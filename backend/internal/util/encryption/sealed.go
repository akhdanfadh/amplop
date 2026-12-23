package encryption

import (
	"errors"
	"fmt"
	"log/slog"

	"amplop/internal/util/sensitive"
)

// errEncode is what an encoder gets in place of a [Sealed].
var errEncode = errors.New("encryption: a Sealed is not encoded; save what KeyID and Reveal return")

// Sealed is a secret as it is stored: the ciphertext [Keyring.Seal] made
// and the ID of the key that made it. It prints and logs as a placeholder
// where fmt or slog calls a method, and encoders refuse it, as a
// [sensitive.Text] does. The zero Sealed holds nothing.
//
// DESIGN: the two parts are unexported and set together, so no code can
// set or swap one part without the other, or pass a ciphertext where a
// secret's text belongs. The ciphertext sits in a [sensitive.Text], whose
// design keeps it out of fmt, slog and encoders even inside another
// struct's unexported field; a Go string holds any bytes.
type Sealed struct {
	keyID      string
	ciphertext sensitive.Text
}

// SealedFrom returns the sealed value a store read as keyID and
// ciphertext. It does not check them; [Keyring.Open] does. Both empty
// gives the zero Sealed.
func SealedFrom(keyID string, ciphertext []byte) Sealed {
	return Sealed{keyID: keyID, ciphertext: sensitive.NewText(string(ciphertext))}
}

// KeyID returns the ID of the key that sealed s, empty for the zero
// Sealed.
func (s Sealed) KeyID() string {
	return s.keyID
}

// Reveal returns the ciphertext itself, still encrypted, for the store
// that saves it. It is not the secret: [Keyring.Open] returns that.
func (s Sealed) Reveal() []byte {
	return []byte(s.ciphertext.Reveal())
}

// IsZero reports whether s holds nothing.
func (s Sealed) IsZero() bool {
	return s.keyID == "" && s.ciphertext.IsZero()
}

// Equal reports whether s and other are the same sealed value. Each
// [Keyring.Seal] draws a new nonce, so two seals of one secret differ.
func (s Sealed) Equal(other Sealed) bool {
	// Not constant-time: neither side is a guess, and a ciphertext is not
	// the secret.
	return s.keyID == other.keyID && s.ciphertext.Reveal() == other.ciphertext.Reveal()
}

// Format writes the placeholder for every verb, as [sensitive.Text.Format]
// does. It implements [fmt.Formatter].
func (s Sealed) Format(f fmt.State, verb rune) {
	s.ciphertext.Format(f, verb)
}

// LogValue returns the placeholder, as [sensitive.Text.LogValue] does. It
// implements [slog.LogValuer].
func (s Sealed) LogValue() slog.Value {
	return s.ciphertext.LogValue()
}

// MarshalText returns an error, so JSON and every other encoder that asks
// for text refuses a Sealed. It implements [encoding.TextMarshaler].
func (s Sealed) MarshalText() ([]byte, error) {
	return nil, errEncode
}
