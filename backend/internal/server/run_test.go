package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A start's error for several missing keys names each, and gives the setting
// that accepts the loss of them all, whole, so an operator can copy it over
// the one they have.
func TestMissingKeysError(t *testing.T) {
	// When
	err := missingKeysError(
		[]string{"72cd6e8422c407fb (authenticator secrets: 2)", "75877bb41d393b5f (connected account tokens: 7)"},
		[]string{"72cd6e8422c407fb", "75877bb41d393b5f"})

	// Then
	assert.EqualError(t, err, "AMPLOP_ENCRYPTION_KEYS lacks 2 keys that stored secrets need: 72cd6e8422c407fb (authenticator secrets: 2); 75877bb41d393b5f (connected account tokens: 7). "+
		"Add them to the end of the list. If they are all lost for good, set AMPLOP_LOST_KEY_IDS=72cd6e8422c407fb,75877bb41d393b5f")
}
