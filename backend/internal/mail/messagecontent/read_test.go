package messagecontent

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A text past the clip is cut at a character's start, so a view never
// shows half a character.
func TestClip(t *testing.T) {
	// "é" takes two bytes and "€" three.
	full := strings.Repeat("a", TextClip)
	for name, c := range map[string]struct {
		text    string
		want    int // the length of the text left
		clipped bool
	}{
		"empty":                    {"", 0, false},
		"as long as the clip":      {full, TextClip, false},
		"one byte past":            {full + "a", TextClip, true},
		"a character starts there": {full + "é", TextClip, true},
		"inside two bytes":         {full[1:] + "é", TextClip - 1, true},
		"inside three bytes":       {full[2:] + "€", TextClip - 2, true},
	} {
		t.Run(name, func(t *testing.T) {
			got, clipped := clip([]byte(c.text))

			assert.Equal(t, c.clipped, clipped)
			assert.Equal(t, c.text[:c.want], string(got))
		})
	}
}
