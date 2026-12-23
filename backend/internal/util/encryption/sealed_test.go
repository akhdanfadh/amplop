package encryption

import (
	"bytes"
	"encoding/gob"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A [Sealed] prints no byte of its ciphertext, alone or in a field. Alone
// it prints and logs as the placeholder, and an encoder gets [errEncode].
func TestSealedPrints(t *testing.T) {
	// Given a sealed value, alone and where fmt can and cannot call its
	// methods.
	ciphertext := []byte("ciphertext-marker")
	value := SealedFrom("7", ciphertext)
	type exported struct{ Value Sealed }
	type unexported struct{ value Sealed }

	// The forms fmt and slog give a string or a byte slice.
	forms := []string{
		string(ciphertext),
		hex.EncodeToString(ciphertext),
		strings.Trim(fmt.Sprint(ciphertext), "[]"),
		strings.Trim(fmt.Sprintf("%#v", ciphertext), "[]byte{}"),
	}
	hidden := func(printed, how string) {
		for _, form := range forms {
			assert.NotContains(t, printed, form, how)
		}
	}

	// When it is printed and logged, then no form shows the ciphertext.
	for name, in := range map[string]any{
		"alone":            value,
		"pointer":          &value,
		"exported field":   exported{value},
		"unexported field": unexported{value},
	} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%q", "%d"} {
			hidden(fmt.Sprintf(verb, in), name+" "+verb)
		}
		var text, asJSON bytes.Buffer
		slog.New(slog.NewTextHandler(&text, nil)).InfoContext(t.Context(), "m", "sealed", in)
		slog.New(slog.NewJSONHandler(&asJSON, nil)).InfoContext(t.Context(), "m", "sealed", in)
		hidden(text.String(), name+" in a text log")
		hidden(asJSON.String(), name+" in a JSON log")
	}

	// And alone it is the placeholder.
	const placeholder = "[redacted]"
	assert.Equal(t, placeholder, fmt.Sprint(value))
	assert.Equal(t, placeholder, fmt.Sprint(Sealed{}))
	var text, asJSON bytes.Buffer
	slog.New(slog.NewTextHandler(&text, nil)).InfoContext(t.Context(), "m", "sealed", value)
	slog.New(slog.NewJSONHandler(&asJSON, nil)).InfoContext(t.Context(), "m", "sealed", value)
	assert.Contains(t, text.String(), "sealed="+placeholder)
	assert.Contains(t, asJSON.String(), `"sealed":"`+placeholder+`"`)

	// And encoders refuse it.
	for _, in := range []any{value, exported{value}} {
		_, err := json.Marshal(in)
		require.ErrorIs(t, err, errEncode)
		require.Error(t, gob.NewEncoder(&bytes.Buffer{}).Encode(in))
	}
}

// Two empty halves are the zero [Sealed], which means "none". One empty
// half is not: it stays a value, which [Keyring.Open] and the tables
// refuse.
func TestSealedFrom(t *testing.T) {
	assert.True(t, SealedFrom("", nil).IsZero())
	assert.True(t, Sealed{}.IsZero())
	for name, value := range map[string]Sealed{
		"both halves":   SealedFrom("1", []byte{1}),
		"no ciphertext": SealedFrom("1", nil),
		"no key":        SealedFrom("", []byte{1}),
	} {
		assert.False(t, value.IsZero(), name)
	}

	// Bytes that are no text come back as they went in.
	value := SealedFrom("1", []byte{0x00, 0xff, 0xfe, 0x80})
	assert.Equal(t, "1", value.KeyID())
	assert.Equal(t, []byte{0x00, 0xff, 0xfe, 0x80}, value.Reveal())
}

func TestSealedEqual(t *testing.T) {
	value := SealedFrom("1", []byte("ciphertext"))

	assert.True(t, value.Equal(SealedFrom("1", []byte("ciphertext"))))
	assert.True(t, Sealed{}.Equal(Sealed{}))
	for name, other := range map[string]Sealed{
		"another key":        SealedFrom("2", []byte("ciphertext")),
		"another ciphertext": SealedFrom("1", []byte("other")),
		"none":               {},
	} {
		assert.False(t, value.Equal(other), name)
	}
}
