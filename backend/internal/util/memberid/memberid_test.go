package memberid

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Only the zero ID is zero.
func TestIDIsZero(t *testing.T) {
	assert.True(t, ID{}.IsZero())
	assert.True(t, From(0).IsZero())
	assert.False(t, From(42).IsZero())
}

// A logged ID reads as its number in both handlers.
func TestIDLogValue(t *testing.T) {
	var out bytes.Buffer
	slog.New(slog.NewTextHandler(&out, nil)).InfoContext(t.Context(), "m", "user_id", From(42))
	slog.New(slog.NewJSONHandler(&out, nil)).InfoContext(t.Context(), "m", "user_id", From(42))

	assert.Contains(t, out.String(), "user_id=42")
	assert.Contains(t, out.String(), `"user_id":42`)
}

// JSON refuses an ID, alone or inside a value, rather than writing {}.
func TestIDMarshalJSON(t *testing.T) {
	_, err := json.Marshal(From(42))
	require.ErrorIs(t, err, errEncode)

	_, err = json.Marshal(struct{ Owner ID }{From(42)})
	require.ErrorIs(t, err, errEncode)
}

// Number verbs and %v print an ID as its number, with the caller's flags.
func TestIDFormat(t *testing.T) {
	cases := []struct {
		format string
		value  any
		want   string
	}{
		{"%d", From(42), "42"},
		{"%v", From(42), "42"},
		{"%+v", struct{ Owner ID }{From(42)}, "{Owner:42}"},
		{"%5d", From(42), "   42"},
		{"%x", From(42), "2a"},
	}
	for _, c := range cases {
		t.Run(c.format, func(t *testing.T) {
			got := fmt.Sprintf(c.format, c.value)

			assert.Equal(t, c.want, got)
		})
	}
}
