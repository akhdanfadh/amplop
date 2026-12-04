package sensitive

import (
	"bytes"
	"encoding/gob"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const text = "correct horse battery staple"

// A [Text] gives back the text it was made from, and empty text makes the
// zero Text.
func TestText(t *testing.T) {
	assert.Equal(t, text, NewText(text).Reveal())
	assert.False(t, NewText(text).IsZero())
	assert.True(t, NewText("").IsZero())
	assert.Empty(t, Text{}.Reveal())
}

// holder keeps a [Text] where fmt can call no method on it.
type holder struct{ unexported Text }

// Every fmt verb prints the [placeholder], and the paths where fmt calls
// no method print an address.
func TestTextFormat(t *testing.T) {
	secret := NewText(text)

	// Every verb fmt documents: Format must not treat one differently.
	for _, verb := range []string{
		"%v", "%+v", "%#v", "%T", "%t", "%b", "%c", "%d", "%o", "%O", "%q", "%x", "%X", "%U",
		"%e", "%E", "%f", "%F", "%g", "%G", "%s", "%p", "%w",
	} {
		assert.NotContains(t, fmt.Sprintf(verb, secret), text, verb)
		assert.NotContains(t, fmt.Sprintf(verb, holder{secret}), text, "in an unexported field: "+verb)
	}
	assert.Equal(t, placeholder, fmt.Sprint(secret))
	assert.Equal(t, placeholder, fmt.Sprint(Text{}))
}

// A [Text] logged as an attribute reads as the [placeholder] in both
// handlers.
func TestTextLogValue(t *testing.T) {
	var out bytes.Buffer
	slog.New(slog.NewTextHandler(&out, nil)).InfoContext(t.Context(), "m", "password", NewText(text))
	slog.New(slog.NewJSONHandler(&out, nil)).InfoContext(t.Context(), "m", "password", NewText(text))

	assert.Contains(t, out.String(), "password="+placeholder)
	assert.Contains(t, out.String(), `"password":"`+placeholder+`"`)
	assert.NotContains(t, out.String(), text)
}

// JSON and gob refuse a [Text] inside a value, and nothing takes it for a
// [fmt.Stringer].
func TestTextEncode(t *testing.T) {
	in := struct{ Password Text }{NewText(text)}

	_, err := json.Marshal(in)
	require.ErrorIs(t, err, errEncode)
	var out bytes.Buffer
	require.Error(t, gob.NewEncoder(&out).Encode(in))
	_, stringer := any(Text{}).(fmt.Stringer)
	assert.False(t, stringer)
}
