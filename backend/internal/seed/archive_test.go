package seed

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pack returns a gzip'd tar archive of one folder with files in it, in
// their order, named by their number.
func pack(t *testing.T, files ...string) []byte {
	t.Helper()
	var packed bytes.Buffer
	zipped := gzip.NewWriter(&packed)
	archive := tar.NewWriter(zipped)
	require.NoError(t, archive.WriteHeader(&tar.Header{Name: "maildir/", Typeflag: tar.TypeDir, Mode: 0o700}))
	for i, file := range files {
		require.NoError(t, archive.WriteHeader(&tar.Header{Name: "maildir/" + string(rune('a'+i)), Mode: 0o600, Size: int64(len(file))}))
		_, err := archive.Write([]byte(file))
		require.NoError(t, err)
	}
	require.NoError(t, archive.Close())
	require.NoError(t, zipped.Close())
	return packed.Bytes()
}

// write saves raw as a file of the test's own and returns its path.
func write(t *testing.T, raw []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "archive.tar.gz")
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	return path
}

// sumOf returns raw's SHA-256 as [archiveSHA256] is written.
func sumOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// The tool takes a message's subject and body and nothing else of it, each
// body once, in characters PostgreSQL and a browser take.
func TestReadArchive(t *testing.T) {
	raw := pack(t,
		"From: writer@people.example\r\nSubject:  Lunch\r\n on Friday \r\nX-Folder: Inbox\r\n\r\nAt noon?\r\n\r\nSee you\r\n",
		"no message",
		"Subject: Lunch again\r\n\r\nAt noon?\n\nSee you",
		"Subject: Nothing to say\r\n\r\n \r\n",
		"Subject: Odd\x00 letters\r\n\r\ntab\there, bell\x07 and byte \xff",
	)

	texts, err := readArchive(write(t, raw), sumOf(raw))

	require.NoError(t, err)
	assert.Equal(t, []Text{
		{Subject: "Lunch on Friday", Body: "At noon?\n\nSee you"},
		{Subject: "Odd letters", Body: "tab\there, bell and byte \uFFFD"},
	}, texts)
}

// A wrong file is refused before any of it is unpacked: a small one can hold
// more than the machine's memory.
func TestReadArchiveRefusesPacked(t *testing.T) {
	const size = 32 << 20
	path := write(t, pack(t, "Subject: Large\r\n\r\n"+strings.Repeat("a", size)))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	_, err := Archive(path).Read()

	runtime.ReadMemStats(&after)
	require.ErrorContains(t, err, "is not the Enron archive")
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(size/4), "bytes of memory asked for")
}

// Text of another file, or of the archive's start alone, would make other
// mail than the numbers of a record say.
func TestReadArchiveRefused(t *testing.T) {
	whole := pack(t, "Subject: One\r\n\r\nOne", "Subject: Two\r\n\r\nTwo")
	for name, raw := range map[string][]byte{
		"another archive":        pack(t, "Subject: Other\r\n\r\nOther"),
		"an archive cut short":   whole[:len(whole)/2],
		"an archive with more":   append(whole[:len(whole):len(whole)], "more"...),
		"a file of another kind": []byte("Not found"),
		"an empty file":          nil,
	} {
		t.Run(name, func(t *testing.T) {
			texts, err := readArchive(write(t, raw), sumOf(whole))

			require.ErrorContains(t, err, "is not the Enron archive")
			assert.Empty(t, texts)
		})
	}

	t.Run("no file", func(t *testing.T) {
		_, err := Archive(filepath.Join(t.TempDir(), "missing")).Read()

		require.ErrorIs(t, err, os.ErrNotExist)
	})

	t.Run("a folder", func(t *testing.T) {
		_, err := Archive(t.TempDir()).Read()

		require.ErrorContains(t, err, "read the archive")
	})

	// The file is the one the sum names, and yet no archive.
	t.Run("no messages", func(t *testing.T) {
		// Its cut falls in a message's body, after its header.
		long := pack(t, "Subject: Long\r\n\r\n"+strings.Repeat(sumOf(whole)+sumOf(nil), 5_000))
		for _, raw := range [][]byte{[]byte("Not found"), whole[:len(whole)/2], long[:len(long)/2], gzipped(t, "no tar archive, "), gzipped(t, "")[:12]} {
			_, err := readArchive(write(t, raw), sumOf(raw))

			require.ErrorContains(t, err, "the archive: ")
		}
	})
}

// gzipped returns text, packed.
func gzipped(t *testing.T, text string) []byte {
	t.Helper()
	var packed bytes.Buffer
	zipped := gzip.NewWriter(&packed)
	_, err := zipped.Write(bytes.Repeat([]byte(text), 100))
	require.NoError(t, err)
	require.NoError(t, zipped.Close())
	return packed.Bytes()
}

// The archive the tool takes is the one measure/fetch-enron.sh downloads,
// which downloads nothing over a damaged one that is there. The facts of its
// mail name it too.
func TestArchiveNamesEnron(t *testing.T) {
	raw := pack(t, "Subject: One\r\n\r\nOne")
	archive := Archive(write(t, raw))

	_, err := archive.Read()

	assert.Equal(t, archiveSHA256, archive.SHA256)
	require.ErrorContains(t, err, sumOf(raw)+", not "+archiveSHA256+"; delete the file and run measure/fetch-enron.sh again")
}
