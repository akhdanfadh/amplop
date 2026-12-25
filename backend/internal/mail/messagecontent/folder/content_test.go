package folder

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"uuid"

	"amplop/internal/mail/messagecontent"
	"amplop/internal/util/microtime"
)

// Two copies of amplop on one folder share its content.
func TestContentTwoStores(t *testing.T) {
	// Given content one store wrote.
	dir := t.TempDir()
	one, other := openStore(t, dir), openStore(t, dir)
	ref := newRef(1)
	put(t, one, ref, "shared")

	// When the other store reads and deletes it.
	got, readErr := read(t, other, ref)
	deleteErr := other.Delete(t.Context(), []messagecontent.Ref{ref})

	// Then it read the content, and the first store has it no more.
	require.NoError(t, readErr)
	assert.Equal(t, "shared", got)
	require.NoError(t, deleteErr)
	_, err := one.Get(t.Context(), ref)
	require.ErrorIs(t, err, messagecontent.ErrNotStored)
}

// Every file starts with gzip's signature (RFC 1952, section 2.3.1),
// whatever a member received, so a later format can be told from it.
func TestPutFormat(t *testing.T) {
	var gzipFile bytes.Buffer
	require.NoError(t, pack(&gzipFile, strings.NewReader("packed by its sender")))
	for name, content := range map[string]string{
		"text":        "<p>Hello</p>",
		"empty":       "",
		"a gzip file": gzipFile.String(),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			store := openStore(t, dir)
			ref := newRef(1)

			put(t, store, ref, content)

			file, err := os.ReadFile(filepath.Join(dir, ownFolder, contentPath(ref)))
			require.NoError(t, err)
			assert.Equal(t, []byte{0x1f, 0x8b}, file[:min(2, len(file))])
			got, err := read(t, store, ref)
			require.NoError(t, err)
			assert.Equal(t, content, got)
		})
	}
}

// A file that is no whole gzip file, or whose checksum does not match, is
// damaged, which tells the caller to fetch the content again. The error is
// no [io.EOF], which a caller could take for the end of the content.
func TestGetDamaged(t *testing.T) {
	content := rows(3000)
	var packed bytes.Buffer
	require.NoError(t, pack(&packed, strings.NewReader(content)))
	good := packed.Bytes()
	require.Greater(t, len(good), 100)
	flipped := func(at int) []byte {
		file := bytes.Clone(good)
		file[at] ^= 1
		return file
	}

	for name, damaged := range map[string][]byte{
		"emptied":                 nil,
		"cut in the signature":    good[:1],
		"cut in the header":       good[:9],
		"cut in the content":      good[:len(good)/2],
		"cut by one byte":         good[:len(good)-1],
		"followed by zeros":       append(bytes.Clone(good), 0, 0, 0),
		"all zeros":               make([]byte, len(good)),
		"changed signature":       flipped(1),
		"changed method":          flipped(2),
		"changed content":         flipped(len(good) / 2),
		"changed checksum":        flipped(len(good) - 5),
		"changed length":          flipped(len(good) - 1),
		"stored as it came":       []byte(content),
		"an unknown format, zstd": []byte("\x28\xb5\x2f\xfd and more"),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			store := openStore(t, dir)
			ref := newRef(1)
			put(t, store, ref, content)
			require.NoError(t, os.WriteFile(filepath.Join(dir, ownFolder, contentPath(ref)), damaged, fileMode))

			_, err := read(t, store, ref)

			require.ErrorIs(t, err, messagecontent.ErrDamaged)
			require.NotErrorIs(t, err, io.EOF)
		})
	}
}

// Closing the content closes its file, and a read after that is no damage.
func TestGetClose(t *testing.T) {
	store := openStore(t, t.TempDir())
	ref := newRef(1)
	put(t, store, ref, string(noise(100_000)))
	content, err := store.Get(t.Context(), ref)
	require.NoError(t, err)

	require.NoError(t, content.Close())

	_, err = io.ReadAll(content)
	require.ErrorIs(t, err, os.ErrClosed)
	require.NotErrorIs(t, err, messagecontent.ErrDamaged)
}

// A link in amplop's folder cannot make amplop read a file outside it,
// e.g. the machine's own.
func TestGetLinkOut(t *testing.T) {
	// Given a link at ref's path to a content file outside the folder.
	dir := t.TempDir()
	store := openStore(t, dir)
	ref := newRef(1)
	put(t, store, ref, "inside")
	outside := filepath.Join(t.TempDir(), "outside")
	name := filepath.Join(dir, ownFolder, contentPath(ref))
	require.NoError(t, os.Rename(name, outside))
	require.NoError(t, os.Symlink(outside, name))

	// When amplop reads ref.
	_, err := read(t, store, ref)

	// Then it is refused, which is not the same as content that is missing.
	require.Error(t, err)
	require.NotErrorIs(t, err, messagecontent.ErrNotStored)
}

// A link at an account's folder cannot make amplop write outside its own
// folder.
func TestPutLinkOut(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	store := openStore(t, dir)
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, ownFolder, accountPath(1))))

	err := store.Put(t.Context(), newRef(1), strings.NewReader("a"))

	require.Error(t, err)
	made, err := os.ReadDir(outside)
	require.NoError(t, err)
	assert.Empty(t, made)
}

// A link at an account's folder cannot make amplop delete a file outside
// its own folder.
func TestDeleteLinkOut(t *testing.T) {
	// Given an account whose folder was moved out, with a link in its place.
	dir := t.TempDir()
	store := openStore(t, dir)
	ref := newRef(1)
	put(t, store, ref, "a")
	account := filepath.Join(dir, ownFolder, accountPath(ref.Account))
	outside := filepath.Join(t.TempDir(), "outside")
	require.NoError(t, os.Rename(account, outside))
	require.NoError(t, os.Symlink(outside, account))

	// When amplop deletes the content.
	err := store.Delete(t.Context(), []messagecontent.Ref{ref})

	// Then it is refused, and the file outside is still there.
	require.Error(t, err)
	assert.Len(t, files(t, outside), 1)
}

// Writes of one ID at once, e.g. by two copies that fetched the same
// message, leave the whole content of one of them.
func TestPutTogether(t *testing.T) {
	store := openStore(t, t.TempDir())
	ref := newRef(1)
	const writers, size = 8, 50_000

	errs := make([]error, writers)
	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			errs[i] = store.Put(t.Context(), ref, strings.NewReader(strings.Repeat(string(rune('a'+i)), size)))
		})
	}
	wg.Wait()

	for _, err := range errs {
		require.NoError(t, err)
	}
	got, err := read(t, store, ref)
	require.NoError(t, err)
	require.Len(t, got, size)
	assert.Equal(t, strings.Repeat(got[:1], size), got)
}

// A write under way shows nothing where content sits, and a listing of
// everything leaves it alone.
func TestListOlderDuringPut(t *testing.T) {
	// Given a write that waits for the rest of its content.
	dir := t.TempDir()
	store, other := openStore(t, dir), openStore(t, dir)
	ref := newRef(1)
	content := holdContent("whole")
	done := make(chan error, 1)
	go func() { done <- store.Put(t.Context(), ref, content) }()
	receive(t, content.reached)

	// When another copy lists everything.
	listed := listAll(t, other)
	stored := files(t, filepath.Join(dir, ownFolder, syncedFolder))

	// Then it finds nothing, and the write ends well.
	assert.Empty(t, listed)
	assert.Empty(t, stored)
	close(content.release)
	require.NoError(t, receive(t, done))
	got, err := read(t, store, ref)
	require.NoError(t, err)
	assert.Equal(t, "whole", got)
}

// A file's age is told by the store's clock, not by the disk's, and one
// written at the cutoff is not older than it.
func TestListOlderClock(t *testing.T) {
	// Given two contents written an hour apart, years ago.
	now := time.Date(2020, 1, 1, 12, 0, 0, 0, time.UTC)
	store, err := Open(t.Context(), t.TempDir(), func() time.Time { return now }, discardLogs())
	require.NoError(t, err)
	closeAfter(t, store)
	older, newer := newRef(1), newRef(1)
	put(t, store, older, "a")
	now = now.Add(time.Hour)
	put(t, store, newer, "b")

	// When the cutoff is the time of the newer one.
	got, err := list(t.Context(), store, now)

	// Then only the older one is listed.
	require.NoError(t, err)
	assert.Equal(t, []messagecontent.Ref{older}, got)
}

// What a crash left unfinished holds part of a member's mail, so a listing
// deletes it once it is [unfinishedAge] old. The listing's own cutoff, here
// one that lists everything, does not count: a younger file may still be
// written.
func TestListOlderUnfinished(t *testing.T) {
	// Given a leftover on each side of the age.
	dir := t.TempDir()
	now := microtime.Now()
	store, err := Open(t.Context(), dir, func() time.Time { return now }, discardLogs())
	require.NoError(t, err)
	closeAfter(t, store)
	writeUnfinished(t, dir, "old", now.Add(-unfinishedAge-time.Second))
	writeUnfinished(t, dir, "young", now.Add(-unfinishedAge+time.Second))

	// When amplop lists everything.
	got, err := list(t.Context(), store, now.Add(time.Hour))

	// Then no leftover is listed, and only the young one is still there.
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, []string{"young"}, files(t, filepath.Join(dir, ownFolder, tmpFolder)))
}

// Two copies that list at once may both find a leftover: the one that
// comes second to delete it goes on.
func TestListOlderUnfinishedGone(t *testing.T) {
	// Given a leftover and a content.
	dir := t.TempDir()
	store := openStore(t, dir)
	ref := newRef(1)
	put(t, store, ref, "a")
	leftover := writeUnfinished(t, dir, "old", microtime.Now().Add(-2*unfinishedAge))

	// When the leftover goes after the listing read the names in tmp/ and
	// before it deletes the file: the listing asks its context at each name,
	// first at tmp/ itself.
	asked := 0
	ctx := &askedContext{Context: t.Context(), onAsk: func() {
		if asked++; asked == 2 {
			assert.NoError(t, os.Remove(leftover))
		}
	}}
	got, err := list(ctx, store, microtime.Now().Add(time.Hour))

	// Then the listing goes on to the content.
	require.NoError(t, err)
	assert.Equal(t, []messagecontent.Ref{ref}, got)
	assert.NoFileExists(t, leftover)
}

// A listing goes on when another copy deletes an account under it.
func TestListOlderDeletedMeanwhile(t *testing.T) {
	// Given accounts with content in several shards each.
	dir := t.TempDir()
	store, other := openStore(t, dir), openStore(t, dir)
	accounts := []int64{1, 2, 3}
	for _, account := range accounts {
		for i := range 5 {
			ref := newRef(account)
			ref.ID[15] = byte(i)
			put(t, store, ref, "a")
		}
	}

	// When every account goes once the listing has named one content.
	deleted := false
	var listErr error
	for _, err := range store.ListOlder(t.Context(), microtime.Now().Add(time.Hour)) {
		if err != nil {
			listErr = err
		}
		if !deleted {
			for _, account := range accounts {
				require.NoError(t, other.DeleteAccount(t.Context(), account))
			}
			deleted = true
		}
	}

	// Then no error comes. How many it names is not promised.
	require.True(t, deleted)
	require.NoError(t, listErr)
}

// Files that were in the content folder before amplop, e.g. another
// program's, are neither listed nor deleted, whatever their names and their
// age, and their folders keep their modes.
func TestListOlderOthersFiles(t *testing.T) {
	// Given folders of another program that bear the names of amplop's own,
	// open to other users, each with an old file.
	dir := t.TempDir()
	theirs := messagecontent.Ref{Account: 1, ID: testID}
	old := microtime.Now().Add(-2 * unfinishedAge)
	names := []string{contentPath(theirs), filepath.Join(tmpFolder, "report.txt")}
	for _, name := range names {
		name = filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(name), folderMode))
		require.NoError(t, os.WriteFile(name, nil, fileMode))
		require.NoError(t, os.Chtimes(name, time.Time{}, old))
	}
	folders := []string{filepath.Join(dir, syncedFolder), filepath.Join(dir, tmpFolder)}
	for _, folder := range folders {
		require.NoError(t, os.Chmod(folder, 0o755))
	}

	// When amplop starts and lists everything.
	listed := listAll(t, openStore(t, dir))

	// Then it named none of them, and they are as they were.
	assert.Empty(t, listed)
	assert.ElementsMatch(t, names, files(t, dir))
	for _, folder := range folders {
		assert.Equal(t, fs.FileMode(0o755), mode(t, folder), folder)
	}
}

// A file amplop did not write, e.g. one copied in by hand, and a link are
// left out of the listing rather than stopping it.
// [TestParseContentPathForeign] lists the paths amplop does not write.
func TestListOlderForeign(t *testing.T) {
	// Given a content, a file beside it, one above it, and a link at a path
	// amplop writes.
	dir := t.TempDir()
	store := openStore(t, dir)
	ref, linked := newRef(1), newRef(1)
	linked.ID[15] = ref.ID[15]
	put(t, store, ref, "a")
	name := filepath.Join(dir, ownFolder, contentPath(ref))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(name), "notes.txt"), nil, fileMode))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ownFolder, writeCheck), nil, fileMode))
	require.NoError(t, os.Symlink(name, filepath.Join(dir, ownFolder, contentPath(linked))))

	// When amplop lists everything.
	got := listAll(t, store)

	// Then only the content is listed.
	assert.Equal(t, []messagecontent.Ref{ref}, got)
}

// An error of the disk reaches the caller, whose job then runs again,
// rather than passing for content that is deleted or that is not there.
func TestContentRefused(t *testing.T) {
	for name, c := range map[string]struct {
		// folder loses the rights that mode leaves out.
		folder string
		mode   fs.FileMode
		call   func(ctx context.Context, store *Store, ref messagecontent.Ref) error
	}{
		"delete": {
			folder: "synced/1/0a", mode: 0o500,
			call: func(ctx context.Context, store *Store, ref messagecontent.Ref) error {
				return store.Delete(ctx, []messagecontent.Ref{ref})
			},
		},
		"delete account": {
			folder: "synced/1/0a", mode: 0o500,
			call: func(ctx context.Context, store *Store, ref messagecontent.Ref) error {
				return store.DeleteAccount(ctx, ref.Account)
			},
		},
		"list": {
			folder: "synced/1", mode: 0,
			call: func(ctx context.Context, store *Store, _ messagecontent.Ref) error {
				_, err := list(ctx, store, microtime.Now())
				return err
			},
		},
		"find unfinished files": {
			folder: "tmp", mode: 0,
			call: func(ctx context.Context, store *Store, _ messagecontent.Ref) error {
				_, err := list(ctx, store, microtime.Now())
				return err
			},
		},
		"delete an unfinished file": {
			folder: "tmp", mode: 0o500,
			call: func(ctx context.Context, store *Store, _ messagecontent.Ref) error {
				_, err := list(ctx, store, microtime.Now())
				return err
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			store := openStore(t, dir)
			ref := messagecontent.Ref{Account: 1, ID: testID}
			put(t, store, ref, "a")
			writeUnfinished(t, dir, "old", microtime.Now().Add(-2*unfinishedAge))
			chmod(t, filepath.Join(dir, ownFolder, c.folder), c.mode)

			err := c.call(t.Context(), store, ref)

			require.ErrorIs(t, err, fs.ErrPermission)
		})
	}
}

// newRef returns a ref no other test uses, in account.
func newRef(account int64) messagecontent.Ref {
	return messagecontent.Ref{Account: account, ID: uuid.New()}
}

// put stores content under ref, failing the test on an error.
func put(t *testing.T, store *Store, ref messagecontent.Ref, content string) {
	t.Helper()
	require.NoError(t, store.Put(t.Context(), ref, strings.NewReader(content)))
}

// read returns ref's content, or the error [Store.Get] or a read of the
// stream gave.
func read(t *testing.T, store *Store, ref messagecontent.Ref) (string, error) {
	t.Helper()
	content, err := store.Get(t.Context(), ref)
	if err != nil {
		return "", err
	}
	defer content.Close()
	b, err := io.ReadAll(content)
	return string(b), err
}

// list collects [Store.ListOlder] until its first error.
func list(ctx context.Context, store *Store, cutoff time.Time) ([]messagecontent.Ref, error) {
	var refs []messagecontent.Ref
	for ref, err := range store.ListOlder(ctx, cutoff) {
		if err != nil {
			return refs, err
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// listAll collects every content the store holds, failing the test on an
// error.
func listAll(t *testing.T, store *Store) []messagecontent.Ref {
	t.Helper()
	refs, err := list(t.Context(), store, microtime.Now().Add(time.Hour))
	require.NoError(t, err)
	return refs
}

// writeUnfinished leaves a file in the content folder dir as a crash during
// a write at the time written would, and returns its path.
func writeUnfinished(t *testing.T, dir, name string, written time.Time) string {
	t.Helper()
	file := filepath.Join(dir, ownFolder, tmpFolder, name)
	require.NoError(t, os.WriteFile(file, nil, fileMode))
	require.NoError(t, os.Chtimes(file, time.Time{}, written))
	return file
}

// heldContent is content whose first read, by when a write has made its
// file, closes reached and waits until the test closes release.
type heldContent struct {
	io.ReadSeeker
	once    sync.Once
	reached chan struct{}
	release chan struct{}
}

func holdContent(s string) *heldContent {
	return &heldContent{
		ReadSeeker: strings.NewReader(s),
		reached:    make(chan struct{}),
		release:    make(chan struct{}),
	}
}

func (c *heldContent) Read(p []byte) (int, error) {
	c.once.Do(func() {
		close(c.reached)
		<-c.release
	})
	return c.ReadSeeker.Read(p)
}

// askedContext calls onAsk each time its Err is asked.
type askedContext struct {
	context.Context
	onAsk func()
}

func (c *askedContext) Err() error {
	c.onAsk()
	return c.Context.Err()
}
