package systememail

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// Nothing saved refuses any send, and settings that have not passed a test
// refuse only a send that requires tested ones. Each error comes with the
// revision of the settings read, none when nothing is saved.
func TestCheckSettings(t *testing.T) {
	tested := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name          string
		saved         *Record
		requireTested bool
		revision      int64
		want          error
	}{
		{"nothing saved", nil, false, 0, ErrNotConfigured},
		{"nothing saved, tested required", nil, true, 0, ErrNotConfigured},
		{"untested", &Record{Revision: 3}, false, 3, nil},
		{"untested, tested required", &Record{Revision: 3}, true, 3, ErrNotTested},
		{"tested, tested required", &Record{TestedAt: &tested, Revision: 3}, true, 3, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			revision, err := checkSettings(c.saved, c.requireTested)

			assert.Equal(t, c.want, err)
			assert.Equal(t, c.revision, revision)
		})
	}
}

func TestTruncate(t *testing.T) {
	assert.Equal(t, "short", truncate("short", 10))
	assert.Equal(t, "abc…", truncate("abcdef", 3))
	assert.Equal(t, "a…", truncate("aé", 2), "a split character is dropped")
}
