package seed

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The caller writes members and mail once a file of the tool's is saved, so
// by then a power cut must lose neither its bytes nor its name: the stack
// would hold members no seeding made, or changed mail that looks whole.
func TestSaveSyncs(t *testing.T) {
	// Given files that write down what each sync finds.
	folder := t.TempDir()
	files := ownFiles{folder: folder, sync: (*os.File).Sync}
	require.NoError(t, files.save("own", []byte("old")))
	var synced []string
	files.sync = func(file *os.File) error {
		raw, err := os.ReadFile(filepath.Join(folder, "own"))
		require.NoError(t, err)
		name := filepath.Base(file.Name())
		if strings.HasPrefix(name, "own.") {
			name = "the unfinished file"
		}
		synced = append(synced, name+", while own holds "+string(raw))
		return file.Sync()
	}

	// When one is saved again.
	require.NoError(t, files.save("own", []byte("new")))

	// Then its bytes are synced before it has its name, and the folder once
	// it has.
	assert.Equal(t, []string{"the unfinished file, while own holds old", filepath.Base(folder) + ", while own holds new"}, synced)
}

// A save that fails says so, and leaves the old file or the new one, and
// nothing beside it.
func TestSaveFails(t *testing.T) {
	broken := errors.New("input/output error")
	syncBut := func(fails func(name string) bool) func(*os.File) error {
		return func(file *os.File) error {
			if fails(file.Name()) {
				return broken
			}
			return file.Sync()
		}
	}
	folderMode := func(mode os.FileMode) func(*testing.T, *ownFiles) {
		return func(t *testing.T, files *ownFiles) {
			t.Helper()
			require.NoError(t, os.Chmod(files.folder, mode))
			t.Cleanup(func() { assert.NoError(t, os.Chmod(files.folder, 0o700)) })
		}
	}
	for name, c := range map[string]struct {
		spoil func(t *testing.T, files *ownFiles)
		want  string
	}{
		"bytes not synced": {want: "old", spoil: func(_ *testing.T, files *ownFiles) {
			files.sync = syncBut(func(name string) bool { return name != files.folder })
		}},
		"name not synced": {want: "new", spoil: func(_ *testing.T, files *ownFiles) {
			files.sync = syncBut(func(name string) bool { return name == files.folder })
		}},
		// It may be read and entered, but not written.
		"no new file": {want: "old", spoil: folderMode(0o500)},
		// It may be written and entered, but not read.
		"folder not opened": {want: "new", spoil: folderMode(0o300)},
	} {
		t.Run(name, func(t *testing.T) {
			files := ownFiles{folder: t.TempDir(), sync: (*os.File).Sync}
			require.NoError(t, files.save("own", []byte("old")))
			c.spoil(t, &files)

			err := files.save("own", []byte("new"))

			require.Error(t, err)
			raw, err := os.ReadFile(filepath.Join(files.folder, "own"))
			require.NoError(t, err)
			assert.Equal(t, c.want, string(raw))
			require.NoError(t, os.Chmod(files.folder, 0o700))
			assert.Equal(t, []string{"own"}, namesIn(t, files.folder))
		})
	}
}

// namesIn returns the names of what folder holds.
func namesIn(t *testing.T, folder string) []string {
	t.Helper()
	entries, err := os.ReadDir(folder)
	require.NoError(t, err)
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}
	return names
}

// The password's file is its owner's alone, also in a content folder that
// others can write and prepared: a file of theirs keeps no mode for it, and
// a link of theirs leads it nowhere.
func TestPasswordPrivate(t *testing.T) {
	// Given a file under the password's name that anyone may read, and links
	// under names a save might write to first.
	files := ownFiles{folder: t.TempDir(), sync: (*os.File).Sync}
	saved := filepath.Join(files.folder, passwordFile)
	require.NoError(t, os.WriteFile(saved, []byte("planted"), 0o600))
	require.NoError(t, os.Chmod(saved, 0o666))
	outside := filepath.Join(t.TempDir(), "outside")
	require.NoError(t, os.WriteFile(outside, []byte("theirs"), 0o600))
	for _, end := range []string{".new", ".tmp"} {
		require.NoError(t, os.Symlink(outside, saved+end))
	}

	// When a password is made.
	made, err := files.newPassword()

	// Then only its owner reads it, and no link was followed.
	require.NoError(t, err)
	info, err := os.Lstat(saved)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode())
	password, err := files.password()
	require.NoError(t, err)
	assert.Equal(t, made.Reveal(), password.Reveal())
	raw, err := os.ReadFile(outside)
	require.NoError(t, err)
	assert.Equal(t, "theirs", string(raw))
}

// The name can be taken by what no save replaces.
func TestSaveNameTaken(t *testing.T) {
	files := ownFiles{folder: t.TempDir(), sync: (*os.File).Sync}
	require.NoError(t, os.MkdirAll(filepath.Join(files.folder, "own", "other"), 0o700))

	err := files.save("own", []byte("new"))

	require.Error(t, err)
	assert.DirExists(t, filepath.Join(files.folder, "own", "other"))
	assert.Equal(t, []string{"own"}, namesIn(t, files.folder))
}

// Facts cut short are never taken for a new stack's: the tool would write
// over what they were of.
func TestReadFactsCutShort(t *testing.T) {
	files := ownFiles{folder: t.TempDir(), sync: (*os.File).Sync}
	require.NoError(t, os.WriteFile(filepath.Join(files.folder, factsFile), []byte(`{"members": 5, `), 0o600))

	facts, err := files.readFacts()

	require.ErrorContains(t, err, "read the seeding's facts")
	assert.Nil(t, facts)
}

// A year past 9999 has no place in JSON's dates (RFC 3339, section 1).
func TestSaveFactsFails(t *testing.T) {
	files := ownFiles{folder: t.TempDir(), sync: (*os.File).Sync}

	err := files.saveFacts(mailFacts{StartedAt: time.Date(10_000, 1, 1, 0, 0, 0, 0, time.UTC)})

	require.ErrorContains(t, err, "save the seeding's facts")
	assert.NoFileExists(t, filepath.Join(files.folder, factsFile))
}

// Only a missing password is gone: a disk's own error is passed on as it
// is.
func TestPasswordNotRead(t *testing.T) {
	files := ownFiles{folder: t.TempDir(), sync: (*os.File).Sync}
	require.NoError(t, os.Mkdir(filepath.Join(files.folder, passwordFile), 0o700))

	_, err := files.password()

	require.ErrorContains(t, err, "read the members' password")
}
