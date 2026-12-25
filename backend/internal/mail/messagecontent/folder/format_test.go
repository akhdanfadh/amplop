package folder

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/messagecontent"
)

// Packed content goes to the disk in writes of [packBuffer]: gzip alone
// makes hundreds for a megabyte of text. Bytes it cannot make smaller
// would not show that, since it writes them in large pieces by itself.
func TestPackWrites(t *testing.T) {
	var file countingWriter

	err := pack(&file, strings.NewReader(rows(60_000)))
	require.NoError(t, err)

	require.Greater(t, file.size, 2*packBuffer)
	assert.LessOrEqual(t, file.writes, file.size/packBuffer+1)
}

// A disk that takes no more bytes fails the write, whether it says so
// while content still comes, when gzip ends, or at the last flush: each
// size here fills one buffer more than the one before.
func TestPackFullDisk(t *testing.T) {
	full := errors.New("no space left on device")
	for name, size := range map[string]int{
		"at the last flush":   10,
		"when gzip ends":      packBuffer + packBuffer/4,
		"while content comes": 1 << 20,
	} {
		t.Run(name, func(t *testing.T) {
			err := pack(failingWriter{full}, bytes.NewReader(noise(size)))

			require.ErrorIs(t, err, full)
		})
	}
}

// A disk's error while a file is read is passed on and is no damage:
// fetching the content again would not repair the disk.
func TestUnpackDiskError(t *testing.T) {
	broken := errors.New("input/output error")
	var file bytes.Buffer
	require.NoError(t, pack(&file, bytes.NewReader(noise(100_000))))
	for name, length := range map[string]int{
		"at the start":       0,
		"in gzip's header":   5,
		"after the header":   10,
		"inside the content": file.Len() / 2,
		"at gzip's checksum": file.Len() - 4,
	} {
		t.Run(name, func(t *testing.T) {
			disk := io.MultiReader(bytes.NewReader(file.Bytes()[:length]), iotest.ErrReader(broken))

			content, err := unpack(io.NopCloser(disk))
			if err == nil {
				_, err = io.ReadAll(content)
			}

			require.ErrorIs(t, err, broken)
			require.NotErrorIs(t, err, messagecontent.ErrDamaged)
		})
	}
}

// noise returns size random bytes, which gzip cannot make smaller.
func noise(size int) []byte {
	b := make([]byte, size)
	_, _ = rand.Read(b)
	return b
}

// rows returns count lines of text, which gzip makes smaller.
func rows(count int) string {
	var text strings.Builder
	for i := range count {
		fmt.Fprintf(&text, "<td>row %d</td>\n", i*i)
	}
	return text.String()
}

// countingWriter counts the writes it takes and their bytes.
type countingWriter struct{ writes, size int }

func (w *countingWriter) Write(p []byte) (int, error) {
	w.writes++
	w.size += len(p)
	return len(p), nil
}

// failingWriter fails every write with err.
type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }
