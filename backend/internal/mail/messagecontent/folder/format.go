package folder

import (
	"bufio"
	"compress/gzip"
	"errors"
	"fmt"
	"io"

	"amplop/internal/mail/messagecontent"
)

// packBuffer is how much packed content is gathered for one write to the
// disk; gzip alone writes text some 250 bytes at a time.
const packBuffer = 32 << 10

// pack writes content to file in the format of a content file.
func pack(file io.Writer, content io.Reader) error {
	buffer := bufio.NewWriterSize(file, packBuffer)
	packed := gzip.NewWriter(buffer)
	if _, err := io.Copy(packed, content); err != nil {
		return err
	}
	if err := packed.Close(); err != nil {
		return err
	}
	return buffer.Flush()
}

// unpacked reads the content of a file that [pack] wrote. A read returns
// [messagecontent.ErrDamaged] when the file is no whole gzip file or its
// checksum does not match, and the file's own error when reading it fails.
//
// DESIGN: gzip's checksum sits at the end of the file (RFC 1952, section
// 2.3), so what was read before the end may be wrong, with no error yet. It
// finds accidents, not tampering: another whole gzip file in this one's
// place, a second one joined on, or a changed date in its header, is not
// noticed.
type unpacked struct {
	content *gzip.Reader
	file    *source
}

// unpack returns the content of file, which closes with it. On an error
// file stays open.
func unpack(file io.ReadCloser) (io.ReadCloser, error) {
	from := &source{ReadCloser: file}
	content, err := gzip.NewReader(from)
	if err != nil {
		return nil, from.explain(err)
	}
	return unpacked{content: content, file: from}, nil
}

func (u unpacked) Read(p []byte) (int, error) {
	n, err := u.content.Read(p)
	// The end of the content is a bare io.EOF.
	if err != nil && err != io.EOF {
		err = u.file.explain(err)
	}
	return n, err
}

func (u unpacked) Close() error {
	u.content.Close() //nolint:errcheck // Damage past what the caller read, or an error it already has.
	return u.file.Close()
}

// source is a file that remembers why reading it failed.
type source struct {
	io.ReadCloser
	err error
}

func (s *source) Read(p []byte) (int, error) {
	n, err := s.ReadCloser.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		s.err = err
	}
	return n, err
}

// explain returns the file's own error if it had one, else err, met while
// unpacking what the file holds, as damage.
func (s *source) explain(err error) error {
	if s.err != nil {
		return s.err
	}
	// Only the text of err: an emptied file's is [io.EOF], which a caller
	// could take for the end of the content.
	return fmt.Errorf("%w: %v", messagecontent.ErrDamaged, err)
}
