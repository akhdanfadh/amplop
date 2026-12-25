package folder

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"os"
	"path"
	"time"

	"amplop/internal/mail/messagecontent"
)

// unfinishedAge is how long a file in [tmpFolder] must have gone without a
// write before a listing deletes it as a crash's leftover; amplop's
// choice, far longer than any write takes.
const unfinishedAge = 24 * time.Hour

// Put stores content, from its current offset to its end, under ref,
// replacing any content there. It returns content's read error, wrapped.
// After an error ref holds its old content or all of the new.
func (s *Store) Put(ctx context.Context, ref messagecontent.Ref, content io.ReadSeeker) error {
	name := contentPath(ref)
	if err := s.put(ctx, name, content); err != nil {
		return fmt.Errorf("put %s: %w", name, err)
	}
	return nil
}

func (s *Store) put(ctx context.Context, name string, content io.Reader) error {
	shard := path.Dir(name)
	for _, dir := range []string{path.Dir(shard), shard} {
		if err := s.makeFolder(s.root, dir); err != nil {
			return err
		}
	}
	return s.writeFile(name, func(file *os.File) error {
		if err := pack(file, content); err != nil {
			return err
		}
		return ctx.Err()
	})
}

// Get returns ref's content as a stream, which the caller closes. It
// returns [messagecontent.ErrNotStored] when the folder has no file for
// ref. It, or a read of the stream, returns [messagecontent.ErrDamaged]
// when the file is no whole gzip file or its checksum does not match.
func (s *Store) Get(ctx context.Context, ref messagecontent.Ref) (io.ReadCloser, error) {
	name := contentPath(ref)
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("get %s: %w", name, err)
	}
	file, err := s.root.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("get %s: %w", name, messagecontent.ErrNotStored)
	}
	if err != nil {
		return nil, fmt.Errorf("get %s: %w", name, err)
	}
	content, err := unpack(file)
	if err != nil {
		file.Close() //nolint:errcheck // Only read.
		return nil, fmt.Errorf("get %s: %w", name, err)
	}
	return content, nil
}

// Delete removes the content of refs; a ref without a file is not an
// error.
func (s *Store) Delete(ctx context.Context, refs []messagecontent.Ref) error {
	for _, ref := range refs {
		name := contentPath(ref)
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("delete %s: %w", name, err)
		}
		// Not synced: a file a power cut brings back has no row, so the
		// sweep deletes it.
		if err := s.root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("delete %s: %w", name, err)
		}
	}
	return nil
}

// DeleteAccount removes account's folder with every file in it.
func (s *Store) DeleteAccount(ctx context.Context, account int64) error {
	name := accountPath(account)
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("delete %s: %w", name, err)
	}
	if err := s.root.RemoveAll(name); err != nil {
		return fmt.Errorf("delete %s: %w", name, err)
	}
	return nil
}

// ListOlder yields the ref of every content last written before cutoff. It
// skips files amplop does not write, e.g. ones copied in by hand, since no
// ref names them. It first deletes the files a crash left unfinished once
// they are old enough that no write can still be under way, whatever cutoff
// is.
func (s *Store) ListOlder(ctx context.Context, cutoff time.Time) iter.Seq2[messagecontent.Ref, error] {
	return func(yield func(messagecontent.Ref, error) bool) {
		err := s.walkOlder(ctx, tmpFolder, s.now().Add(-unfinishedAge), func(name string) error {
			if err := s.root.Remove(name); !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		})
		if err != nil {
			yield(messagecontent.Ref{}, fmt.Errorf("delete unfinished files: %w", err))
			return
		}
		err = s.walkOlder(ctx, syncedFolder, cutoff, func(name string) error {
			ref, ok := parseContentPath(name)
			if ok && !yield(ref, nil) {
				return fs.SkipAll
			}
			return nil
		})
		if err != nil {
			yield(messagecontent.Ref{}, fmt.Errorf("list content: %w", err))
		}
	}
}

// walkOlder calls visit with the path of each file under dir last written
// before cutoff, until visit returns an error, and returns that error, or
// nil for [fs.SkipAll]. A file or folder deleted meanwhile is no error: it
// is visited or left out.
func (s *Store) walkOlder(ctx context.Context, dir string, cutoff time.Time, visit func(name string) error) error {
	return fs.WalkDir(s.root.FS(), dir, func(name string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var info fs.FileInfo
		if err == nil {
			info, err = entry.Info()
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			return nil
		}
		return visit(name)
	})
}
