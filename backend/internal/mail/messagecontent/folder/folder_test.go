package folder

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/messagecontent"
	"amplop/internal/util/microtime"
)

// Another user of the machine reaches nothing amplop makes, also under a
// umask that takes no rights away.
func TestModes(t *testing.T) {
	defer syscall.Umask(syscall.Umask(0))
	dir := filepath.Join(t.TempDir(), "content")
	store := openStore(t, dir)

	put(t, store, newRef(1), "a")

	seen := 0
	err := filepath.WalkDir(dir, func(name string, entry fs.DirEntry, err error) error {
		require.NoError(t, err)
		info, err := entry.Info()
		require.NoError(t, err)
		assert.Zero(t, info.Mode().Perm()&0o077, "%s has mode %s", name, info.Mode())
		seen++
		return nil
	})
	require.NoError(t, err)
	// The content folder, amplop's own, tmp, synced, the account, the shard,
	// and the file.
	assert.Equal(t, 7, seen)
}

func TestCheckRestricted(t *testing.T) {
	for _, mode := range []fs.FileMode{0o700, 0o500} {
		require.NoError(t, checkRestricted(fs.ModeDir|mode), "%#o", mode)
	}
	for _, mode := range []fs.FileMode{0o710, 0o720, 0o740, 0o701, 0o702, 0o704, 0o750, 0o755} {
		require.Error(t, checkRestricted(fs.ModeDir|mode), "%#o", mode)
	}
}

// amplop's folder open to other users, e.g. after a restore that kept no
// modes, is closed at start, and the operator, who may have opened it on
// purpose, reads that it was. The content folder's own mode is the
// operator's.
func TestOpenRestrictsFolder(t *testing.T) {
	// Given amplop's folder, and the operator's around it, open to other
	// users.
	dir := t.TempDir()
	openStore(t, dir)
	own := filepath.Join(dir, ownFolder)
	require.NoError(t, os.Chmod(dir, 0o755))
	require.NoError(t, os.Chmod(own, 0o755))

	// When amplop starts, and starts again.
	var first, second bytes.Buffer
	for _, logs := range []*bytes.Buffer{&first, &second} {
		store, err := Open(t.Context(), dir, microtime.Now, slog.New(slog.NewTextHandler(logs, nil)))
		require.NoError(t, err)
		closeAfter(t, store)
	}

	// Then only its own is closed, with one warning that names it, and the
	// second start finds nothing to say.
	assert.Equal(t, fs.FileMode(0o755), mode(t, dir))
	assert.Equal(t, folderMode, mode(t, own))
	assert.Equal(t, 1, strings.Count(first.String(), "\n"), first.String())
	assert.Contains(t, first.String(), "level=WARN")
	assert.Contains(t, first.String(), "folder="+own+"\n")
	assert.Empty(t, second.String())
}

// Another user who can write the content folder can move amplop's away and
// put one of their own in its place. A running amplop stays on the folder it
// opened, so what they put there reaches no member.
func TestStoreKeepsFolder(t *testing.T) {
	// Given a store with content of two accounts and an old unfinished file,
	// whose folder was moved, with a copy of it in its place that holds forged
	// mail.
	dir := t.TempDir()
	store := openStore(t, dir)
	kept, unused, disconnected, later := newRef(1), newRef(1), newRef(2), newRef(1)
	for _, ref := range []messagecontent.Ref{kept, unused, disconnected} {
		put(t, store, ref, "real")
	}
	own, moved := filepath.Join(dir, ownFolder), filepath.Join(dir, "moved")
	writeUnfinished(t, dir, "old", microtime.Now().Add(-2*unfinishedAge))
	require.NoError(t, os.Rename(own, moved))
	require.NoError(t, os.CopyFS(own, os.DirFS(moved)))
	other := openStore(t, dir)
	put(t, other, newRef(1), "forged")
	put(t, other, kept, "forged")
	planted := files(t, own)

	// When amplop uses every call.
	got, readErr := read(t, store, kept)
	put(t, store, later, "later")
	deleteErr := store.Delete(t.Context(), []messagecontent.Ref{unused})
	accountErr := store.DeleteAccount(t.Context(), disconnected.Account)
	listed := listAll(t, store)

	// Then each worked in the folder it opened, and the other is as it was.
	require.NoError(t, readErr)
	assert.Equal(t, "real", got)
	require.NoError(t, deleteErr)
	require.NoError(t, accountErr)
	assert.ElementsMatch(t, []messagecontent.Ref{kept, later}, listed)
	assert.ElementsMatch(t, []string{contentPath(kept), contentPath(later)}, files(t, moved))
	assert.Equal(t, planted, files(t, own))
}

// amplop does not start on a folder that stays open to other users, who
// could read members' mail, says why, and logs no warning that it closed
// the folder.
func TestOpenStaysOpen(t *testing.T) {
	for name, c := range map[string]struct {
		chmod error
		want  string
	}{
		// E.g. an SMB share.
		"disk that keeps no modes": {chmod: nil, want: "open to other users"},
		"another user's folder":    {chmod: fs.ErrPermission, want: fs.ErrPermission.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			// Given an open folder whose mode does not change.
			dir := t.TempDir()
			store := openStore(t, dir)
			require.NoError(t, os.Chmod(filepath.Join(dir, ownFolder), 0o755))
			store.chmod = func(*os.Root, string, fs.FileMode) error { return c.chmod }
			var logs bytes.Buffer

			// When the store prepares the folder, as every start does.
			err := store.prepare(t.Context(), slog.New(slog.NewTextHandler(&logs, nil)))

			// Then the start fails with the reason, and nothing is logged.
			require.ErrorContains(t, err, c.want)
			assert.Empty(t, logs.String())
		})
	}
}

// A folder that cannot keep content stops amplop at start, not at the
// first message.
func TestOpenRefused(t *testing.T) {
	t.Run("in a folder amplop cannot write", func(t *testing.T) {
		parent := t.TempDir()
		chmod(t, parent, 0o500)

		_, err := Open(t.Context(), filepath.Join(parent, "content"), microtime.Now, discardLogs())

		require.ErrorIs(t, err, fs.ErrPermission)
	})

	t.Run("not readable", func(t *testing.T) {
		dir := t.TempDir()
		chmod(t, dir, 0)

		_, err := Open(t.Context(), dir, microtime.Now, discardLogs())

		require.ErrorIs(t, err, fs.ErrPermission)
	})

	t.Run("not writable", func(t *testing.T) {
		dir := t.TempDir()
		chmod(t, dir, 0o500)

		_, err := Open(t.Context(), dir, microtime.Now, discardLogs())

		require.ErrorIs(t, err, fs.ErrPermission)
	})

	t.Run("synced not writable", func(t *testing.T) {
		dir := t.TempDir()
		openStore(t, dir)
		chmod(t, filepath.Join(dir, ownFolder, syncedFolder), 0o500)

		_, err := Open(t.Context(), dir, microtime.Now, discardLogs())

		require.ErrorIs(t, err, fs.ErrPermission)
	})

	// Without the right to enter it, amplop cannot even read its mode.
	t.Run("own folder not enterable", func(t *testing.T) {
		dir := t.TempDir()
		openStore(t, dir)
		chmod(t, filepath.Join(dir, ownFolder), 0o600)

		_, err := Open(t.Context(), dir, microtime.Now, discardLogs())

		require.ErrorIs(t, err, fs.ErrPermission)
	})

	// A link out would make amplop take over a folder outside the operator's.
	t.Run("own folder is a link out", func(t *testing.T) {
		dir, outside := t.TempDir(), t.TempDir()
		require.NoError(t, os.Chmod(outside, 0o755))
		require.NoError(t, os.Symlink(outside, filepath.Join(dir, ownFolder)))

		_, err := Open(t.Context(), dir, microtime.Now, discardLogs())

		require.Error(t, err)
		assert.Equal(t, fs.FileMode(0o755), mode(t, outside))
		assert.Empty(t, holds(t, outside))
	})

	// The name is taken, but nothing is there to open.
	t.Run("own folder is a dangling link", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.Symlink("gone", filepath.Join(dir, ownFolder)))

		_, err := Open(t.Context(), dir, microtime.Now, discardLogs())

		require.ErrorIs(t, err, fs.ErrNotExist)
	})

	// Opened, a pipe would hang the start with no reason to read.
	t.Run("own folder is a pipe", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, syscall.Mkfifo(filepath.Join(dir, ownFolder), 0o600))
		done := make(chan error, 1)

		go func() {
			_, err := Open(t.Context(), dir, microtime.Now, discardLogs())
			done <- err
		}()

		require.ErrorContains(t, receive(t, done), ownFolder+" is no folder")
	})

	// A link would keep mail in a folder amplop did not close.
	t.Run("synced is a link out", func(t *testing.T) {
		dir, outside := t.TempDir(), t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, ownFolder), folderMode))
		require.NoError(t, os.Symlink(outside, filepath.Join(dir, ownFolder, syncedFolder)))

		_, err := Open(t.Context(), dir, microtime.Now, discardLogs())

		require.Error(t, err)
		assert.Empty(t, holds(t, outside))
	})

	t.Run("not synced", func(t *testing.T) {
		dir := t.TempDir()
		broken := errors.New("operation not supported")

		_, err := open(t.Context(), dir, microtime.Now, discardLogs(), func(*os.File) error { return broken })

		require.ErrorIs(t, err, broken)
	})

	// The folder loses its rights only after amplop opened it, at its first
	// sync.
	t.Run("own folder not readable for a sync", func(t *testing.T) {
		dir := t.TempDir()
		own := filepath.Join(dir, ownFolder)
		sync := func(file *os.File) error {
			if filepath.Clean(file.Name()) == own {
				chmod(t, own, 0o300)
			}
			return nil
		}

		_, err := open(t.Context(), dir, microtime.Now, discardLogs(), sync)

		require.ErrorIs(t, err, fs.ErrPermission)
	})

	// Its content would stay after a member disconnects.
	t.Run("deletes nothing", func(t *testing.T) {
		dir := t.TempDir()
		sync := func(*os.File) error {
			if _, err := os.Stat(filepath.Join(dir, ownFolder, writeCheck)); err == nil {
				chmod(t, filepath.Join(dir, ownFolder, syncedFolder), 0o500)
			}
			return nil
		}

		_, err := open(t.Context(), dir, microtime.Now, discardLogs(), sync)

		require.ErrorIs(t, err, fs.ErrPermission)
	})
}

// Copies of amplop that start at once on a new folder all succeed and
// leave no trial file.
func TestOpenTogether(t *testing.T) {
	// Given a copy during whose start another starts at each step: both make
	// the same folders, and write and remove the same trial file.
	dir := t.TempDir()
	starts := 0
	sync := func(file *os.File) error {
		starts++
		openStore(t, dir)
		return file.Sync()
	}

	// When that copy starts.
	store, err := open(t.Context(), dir, microtime.Now, discardLogs(), sync)

	// Then every start succeeded, and no file is left.
	require.NoError(t, err)
	closeAfter(t, store)
	assert.Positive(t, starts)
	assert.Empty(t, files(t, dir))
}

// The store [Open] returns syncs with the real call, which refuses a closed
// file. The tests of what is synced, and when, put their own in its place.
func TestOpenSyncs(t *testing.T) {
	store := openStore(t, t.TempDir())
	file, err := os.Create(filepath.Join(t.TempDir(), "closed"))
	require.NoError(t, err)
	require.NoError(t, file.Close())

	err = store.sync(file)

	require.ErrorIs(t, err, os.ErrClosed)
}

// A power cut after a start does not lose the name of amplop's folder: it is
// synced in the operator's.
func TestOpenSyncsOwnFolder(t *testing.T) {
	dir := t.TempDir()
	var synced []string
	sync := func(file *os.File) error {
		if filepath.Clean(file.Name()) == dir {
			synced = append(synced, holds(t, dir))
		}
		return file.Sync()
	}

	store, err := open(t.Context(), dir, microtime.Now, discardLogs(), sync)
	require.NoError(t, err)
	closeAfter(t, store)

	assert.Equal(t, []string{ownFolder}, synced)
}

// A caller commits the row that names a content once Put returns, so by
// then a power cut must lose neither the content nor a name on its path
// under amplop's folder. Synced after its rename, the file could be empty
// under its name; dated after its sync, it could come back with another age.
func TestPutSyncs(t *testing.T) {
	// Given a store that writes down what each sync finds.
	dir := t.TempDir()
	now := time.Date(2020, 1, 1, 12, 0, 0, 0, time.UTC)
	store, err := Open(t.Context(), dir, func() time.Time { return now }, discardLogs())
	require.NoError(t, err)
	closeAfter(t, store)
	ref := messagecontent.Ref{Account: 42, ID: testID}
	var synced []string
	var dates []time.Time
	store.sync = func(file *os.File) error {
		info, err := file.Stat()
		require.NoError(t, err)
		synced = append(synced, relative(t, filepath.Join(dir, ownFolder), file.Name())+" holds "+holds(t, file.Name()))
		dates = append(dates, info.ModTime().UTC())
		return file.Sync()
	}

	// When amplop stores a content.
	put(t, store, ref, "whole")

	// Then every folder is synced once the name in it is there, and the file
	// once its content and its date are.
	require.Len(t, synced, 4)
	assert.Equal(t, "synced holds 42", synced[0])
	assert.Equal(t, "synced/42 holds 0a", synced[1])
	assert.Regexp(t, "^tmp/.* holds whole$", synced[2])
	assert.Equal(t, now, dates[2])
	assert.Equal(t, "synced/42/0a holds "+testID.String(), synced[3])
}

// A write that made a folder may fail before the folder's name is synced,
// so the retry, which finds the folder there, syncs it again.
func TestPutRetrySyncsParent(t *testing.T) {
	// Given a write that failed to sync the folder that holds the new
	// account's.
	dir := t.TempDir()
	store := openStore(t, dir)
	ref := newRef(42)
	broken := errors.New("input/output error")
	store.sync = func(*os.File) error { return broken }
	require.ErrorIs(t, store.Put(t.Context(), ref, strings.NewReader("a")), broken)
	require.DirExists(t, filepath.Join(dir, ownFolder, accountPath(42)))
	var synced []string
	store.sync = func(file *os.File) error {
		synced = append(synced, relative(t, filepath.Join(dir, ownFolder), file.Name()))
		return file.Sync()
	}

	// When the write runs again.
	put(t, store, ref, "a")

	// Then that folder is synced.
	assert.Contains(t, synced, syncedFolder)
}

// A write that fails leaves the old content, or once the new has its name
// all of the new, and nothing of the new anywhere else.
func TestPutFails(t *testing.T) {
	broken := errors.New("input/output error")
	isShard := func(file *os.File) bool {
		return filepath.Base(filepath.Dir(filepath.Dir(file.Name()))) == syncedFolder
	}
	isUnfinished := func(file *os.File) bool { return filepath.Base(filepath.Dir(file.Name())) == tmpFolder }
	for name, c := range map[string]struct {
		content io.ReadSeeker
		sync    func(*os.File) error
		err     error
		want    string
	}{
		"content not read to its end keeps the old": {
			content: failingContent{Reader: io.MultiReader(strings.NewReader("ne"), iotest.ErrReader(broken))},
			sync:    (*os.File).Sync,
			err:     broken,
			want:    "old",
		},
		"file not synced keeps the old": {
			content: strings.NewReader("new"),
			sync: func(file *os.File) error {
				if isUnfinished(file) {
					return broken
				}
				return file.Sync()
			},
			err:  broken,
			want: "old",
		},
		// Closing the file early is how the test makes the store's own close
		// fail.
		"file not closed keeps the old": {
			content: strings.NewReader("new"),
			sync: func(file *os.File) error {
				if isUnfinished(file) {
					return errors.Join(file.Sync(), file.Close())
				}
				return file.Sync()
			},
			err:  os.ErrClosed,
			want: "old",
		},
		"name not synced has the new": {
			content: strings.NewReader("new"),
			sync: func(file *os.File) error {
				if isShard(file) {
					return broken
				}
				return file.Sync()
			},
			err:  broken,
			want: "new",
		},
	} {
		t.Run(name, func(t *testing.T) {
			// Given old content.
			dir := t.TempDir()
			ref := newRef(1)
			store := openStore(t, dir)
			put(t, store, ref, "old")
			store.sync = c.sync

			// When the write of the new content fails.
			err := store.Put(t.Context(), ref, c.content)

			// Then the one file there holds the old or the new, as the row says.
			require.ErrorIs(t, err, c.err)
			assert.Equal(t, []string{contentPath(ref)}, files(t, filepath.Join(dir, ownFolder)))
			got, err := read(t, store, ref)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}

// A write that cannot make its file fails.
func TestPutRefused(t *testing.T) {
	dir := t.TempDir()
	store := openStore(t, dir)
	chmod(t, filepath.Join(dir, ownFolder, tmpFolder), 0o500)

	err := store.Put(t.Context(), newRef(1), strings.NewReader("a"))

	require.ErrorIs(t, err, fs.ErrPermission)
}

// A write whose unfinished file someone deleted fails once it cannot date
// the file, before it syncs or renames it.
func TestPutUnfinishedGone(t *testing.T) {
	// Given a write that waits for its content, and whose file is gone.
	dir := t.TempDir()
	store := openStore(t, dir)
	content := holdContent("a")
	done := make(chan error, 1)
	go func() { done <- store.Put(t.Context(), newRef(1), content) }()
	receive(t, content.reached)
	unfinished := files(t, filepath.Join(dir, ownFolder, tmpFolder))
	require.Len(t, unfinished, 1)
	require.NoError(t, os.Remove(filepath.Join(dir, ownFolder, tmpFolder, unfinished[0])))

	// When the content comes, and a sync would fail in another way.
	store.sync = func(*os.File) error { return errors.New("input/output error") }
	close(content.release)

	// Then the write fails because the file is gone.
	require.ErrorIs(t, receive(t, done), fs.ErrNotExist)
}

// No call leaves a file open, whether it succeeds or fails: a server runs
// for months, and the system limits how many it may hold.
func TestFilesClosed(t *testing.T) {
	broken := errors.New("input/output error")
	for name, c := range map[string]struct {
		// prepare makes the call fail, where it should.
		prepare func(t *testing.T, dir string, ref messagecontent.Ref)
		call    func(t *testing.T, store *Store, dir string, ref messagecontent.Ref) error
		err     error
	}{
		"write": {
			call: func(t *testing.T, store *Store, _ string, ref messagecontent.Ref) error {
				return store.Put(t.Context(), ref, strings.NewReader("new"))
			},
		},
		"failed write": {
			call: func(t *testing.T, store *Store, _ string, ref messagecontent.Ref) error {
				return store.Put(t.Context(), ref, failingContent{Reader: iotest.ErrReader(broken)})
			},
			err: broken,
		},
		"read of damaged content": {
			prepare: func(t *testing.T, dir string, ref messagecontent.Ref) {
				require.NoError(t, os.Truncate(filepath.Join(dir, ownFolder, contentPath(ref)), 0))
			},
			call: func(t *testing.T, store *Store, _ string, ref messagecontent.Ref) error {
				_, err := store.Get(t.Context(), ref)
				return err
			},
			err: messagecontent.ErrDamaged,
		},
		"start": {
			call: func(t *testing.T, _ *Store, dir string, _ messagecontent.Ref) error {
				store, err := Open(t.Context(), dir, microtime.Now, discardLogs())
				require.NoError(t, err)
				return store.root.Close()
			},
		},
		"failed start": {
			prepare: func(t *testing.T, dir string, _ messagecontent.Ref) {
				chmod(t, filepath.Join(dir, ownFolder, syncedFolder), 0o500)
			},
			call: func(t *testing.T, _ *Store, dir string, _ messagecontent.Ref) error {
				_, err := Open(t.Context(), dir, microtime.Now, discardLogs())
				return err
			},
			err: fs.ErrPermission,
		},
	} {
		t.Run(name, func(t *testing.T) {
			// Given a store with content, and no garbage collection, which
			// would close a file the call left open.
			dir := t.TempDir()
			store := openStore(t, dir)
			ref := newRef(1)
			put(t, store, ref, "old")
			if c.prepare != nil {
				c.prepare(t, dir, ref)
			}
			defer debug.SetGCPercent(debug.SetGCPercent(-1))
			before := openFiles(t)

			// When amplop makes the call.
			err := c.call(t, store, dir, ref)

			// Then as many files are open as before.
			after := openFiles(t)
			require.ErrorIs(t, err, c.err)
			assert.Equal(t, before, after)
		})
	}
}

// openFiles returns how many files this process holds open.
func openFiles(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/dev/fd")
	require.NoError(t, err)
	return len(entries)
}

// openStore opens a [Store] on dir until the test ends, failing the test on
// an error.
func openStore(t *testing.T, dir string) *Store {
	t.Helper()
	store, err := Open(t.Context(), dir, microtime.Now, discardLogs())
	require.NoError(t, err)
	closeAfter(t, store)
	return store
}

// closeAfter closes store's folder when the test ends. If it stayed open,
// the garbage collector could close it while [TestFilesClosed] counts the
// open files.
func closeAfter(t *testing.T, store *Store) {
	t.Helper()
	t.Cleanup(func() { assert.NoError(t, store.root.Close()) })
}

// receive returns the next value from c, or its zero value once c is
// closed. It fails the test when neither comes, which only a hang causes.
func receive[T any](t *testing.T, c <-chan T) T {
	t.Helper()
	select {
	case value := <-c:
		return value
	case <-time.After(time.Minute):
		require.FailNow(t, "nothing came within a minute")
		panic("unreachable")
	}
}

// discardLogs returns a logger for a test that reads no logs.
func discardLogs() *slog.Logger { return slog.New(slog.DiscardHandler) }

// chmod gives the folder name mode until the test ends, when its owner gets
// every right back, so the test's folder can be deleted.
func chmod(t *testing.T, name string, mode fs.FileMode) {
	t.Helper()
	require.NoError(t, os.Chmod(name, mode))
	t.Cleanup(func() { assert.NoError(t, os.Chmod(name, folderMode)) })
}

// mode returns the rights on the folder name.
func mode(t *testing.T, name string) fs.FileMode {
	t.Helper()
	info, err := os.Stat(name)
	require.NoError(t, err)
	return info.Mode().Perm()
}

// files returns the path under dir of everything in it that is no folder.
func files(t *testing.T, dir string) []string {
	t.Helper()
	var names []string
	err := filepath.WalkDir(dir, func(name string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			names = append(names, relative(t, dir, name))
		}
		return err
	})
	require.NoError(t, err)
	return names
}

// relative returns name's path under dir.
func relative(t *testing.T, dir, name string) string {
	t.Helper()
	path, err := filepath.Rel(dir, name)
	require.NoError(t, err)
	return path
}

// holds returns the names in the folder name, or the content of the file
// name.
func holds(t *testing.T, name string) string {
	t.Helper()
	info, err := os.Stat(name)
	require.NoError(t, err)
	if info.IsDir() {
		entries, err := os.ReadDir(name)
		require.NoError(t, err)
		var names []string
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		return strings.Join(names, ", ")
	}
	file, err := os.Open(name)
	require.NoError(t, err)
	defer file.Close()
	content, err := unpack(file)
	require.NoError(t, err)
	b, err := io.ReadAll(content)
	require.NoError(t, err)
	return string(b)
}

// failingContent is content that cannot seek, which [Store.Put] never asks
// of it.
type failingContent struct{ io.Reader }

func (failingContent) Seek(int64, int) (int64, error) { return 0, errors.ErrUnsupported }
