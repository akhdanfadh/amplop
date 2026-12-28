package seed

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/mail"
	"os"
	"strings"
	"unicode"
)

// archiveSHA256 is the SHA-256 of the archive of the Enron mail the tool
// takes its text from, the version of 7 May 2015:
// https://www.cs.cmu.edu/~enron/enron_mail_20150507.tar.gz
const archiveSHA256 = "b3da1b3fe0369ec3140bb4fbce94702c33b7da810ec15d718b3fadf5cd748ca7"

// Words says whose words a seeding makes its mail of.
type Words int

const (
	// ArchiveWords are the texts of [Settings.Archive].
	ArchiveWords Words = iota
	// MadeUpWords are for a stack that only tries the measuring run: a search
	// index of them is not as large as one of real mail, so nothing is
	// measured on it.
	MadeUpWords
)

// Text is a subject and a body to make mail of. Of a message of the archive
// it is these two as they are, and no other field.
//
// DESIGN: The archive is real people's mail. A body still holds what they
// wrote, names, addresses, and phone numbers included, which no pattern
// could find for sure, so no text of it goes into the repository, a record,
// or a log.
type Text struct {
	Subject string
	Body    string
}

// Source is where texts are from.
type Source struct {
	SHA256 string // of the archive; empty for made-up words
	Read   func() ([]Text, error)
}

// Archive returns the source of the text of every message of the archive at
// path whose body no earlier one has, in the archive's order. Its Read
// returns an error if the file is not the archive of the Enron mail that
// measure/fetch-enron.sh downloads.
func Archive(path string) Source {
	return Source{SHA256: archiveSHA256, Read: func() ([]Text, error) { return readArchive(path, archiveSHA256) }}
}

// readArchive reads the archive at path as [Archive] says, whose SHA-256 is
// want; a test packs its own.
func readArchive(path, want string) ([]Text, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open the archive: %w", err)
	}
	defer file.Close() //nolint:errcheck // Only read.

	// The sum first, for one more read of the file: nothing of a wrong one is
	// unpacked, which a small file can make very large.
	sum := sha256.New()
	if _, err := io.Copy(sum, whole(file)); err != nil {
		return nil, fmt.Errorf("read the archive: %w", err)
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != want {
		return nil, fmt.Errorf("%s is not the Enron archive: its SHA-256 is %s, not %s; delete the file and run measure/fetch-enron.sh again", path, got, want)
	}
	return readTexts(bufio.NewReaderSize(whole(file), 1<<20))
}

// whole returns file from its start, wherever another reader of it stands.
func whole(file io.ReaderAt) io.Reader { return io.NewSectionReader(file, 0, math.MaxInt64) }

// readTexts returns the texts of the gzip'd tar archive, as
// [Archive] says.
func readTexts(archive io.Reader) ([]Text, error) {
	unpacked, err := gzip.NewReader(archive)
	if err != nil {
		return nil, fmt.Errorf("unpack the archive: %w", err)
	}
	files := tar.NewReader(unpacked)
	var texts []Text
	seen := map[[sha256.Size]byte]bool{}
	for {
		entry, err := files.Next()
		if errors.Is(err, io.EOF) {
			return texts, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read the archive: %w", err)
		}
		if entry.Typeflag != tar.TypeReg {
			continue
		}
		message, err := mail.ReadMessage(bufio.NewReader(files))
		if err != nil {
			continue // 27 of the archive's 517,401 files are no message.
		}
		raw, err := io.ReadAll(message.Body)
		if err != nil {
			return nil, fmt.Errorf("read the archive: %w", err)
		}
		body := clean(string(raw))
		key := sha256.Sum256([]byte(body))
		if body == "" || seen[key] {
			continue
		}
		seen[key] = true
		texts = append(texts, Text{Subject: strings.Join(strings.Fields(clean(message.Header.Get("Subject"))), " "), Body: body})
	}
}

// clean returns s without the control characters PostgreSQL or a browser
// refuses, with line ends as \n, and without space around it.
func clean(s string) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\r\n", "\n")
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s))
}
