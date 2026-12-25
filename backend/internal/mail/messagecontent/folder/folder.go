// Package folder keeps message content as files in one folder of the
// server's disk.
//
// In the operator's folder amplop makes one of its own, amplop-content/. It
// holds synced/<connected account>/<shard>/<blob ID>, one file for each
// content, and tmp/, the files still being written.
//
// DESIGN: Every content file starts with the signature of its format, today
// gzip's (RFC 1952, section 2.3.1), so a later format, e.g. an encrypted
// one, is told by its first bytes under the same name, and files stored
// today are read without a rewrite. A format that has no signature gets one
// from amplop. Content is never stored as it came: a member can receive a
// file that starts with any of these.
package folder

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"time"
)

// Only the user amplop runs as reads content: another user of the machine
// could otherwise read members' mail.
const (
	folderMode fs.FileMode = 0o700
	fileMode   fs.FileMode = 0o600
)

// ownFolder is the folder amplop makes for itself in the one the operator
// names, which may hold other programs' files, or be a mount that other
// users can write. Only amplop's user enters it.
const ownFolder = "amplop-content"

// tmpFolder holds the files [Store.Put] has not finished, so every file
// under [syncedFolder] is whole.
const tmpFolder = "tmp"

// writeCheck is the file [Open] writes to prove that it can. Its name is
// fixed, so the next start replaces one a crash left, and is no content's,
// so a listing leaves it out.
const writeCheck = syncedFolder + "/.write-check"

// Store keeps content in one folder. Several stores, in one process or in
// several, may use the same folder at once.
//
// A call looks at its context only between its steps: one on a network
// mount that stops answering waits until it answers, since Go cannot cancel
// a call on a file.
type Store struct {
	// root is [ownFolder]. It refuses a path, or a link in it, that leads out
	// of the folder, and stays on this folder when another user, who can
	// write the one around it, puts another in its place ([os.Root]).
	root *os.Root
	now  func() time.Time
	// sync writes a file or a folder through to the disk; a test replaces
	// it to see the order or to fail it.
	sync func(*os.File) error
	// chmod changes the mode of the root; a test replaces it to play a disk
	// that keeps no modes.
	chmod func(root *os.Root, name string, mode fs.FileMode) error
}

// Open returns the store that keeps content in amplop-content, a folder it
// makes in dir, and dates each file with now. It creates dir if it is
// missing, and leaves its mode alone. It closes amplop-content to other
// users, and logs a warning if it was open. It returns an error if it
// cannot create or open either folder, if amplop-content stays open, or if
// it cannot write a file there the way [Store.Put] does, e.g. when another
// user owns it. ctx is for the log alone.
//
// The store stays on the folder it opened, also when that is moved and
// another takes its name, so a restore in its place shows only after a
// restart.
//
// An amplop-content that another user put in dir is refused if it is a link
// out of dir, or if amplop cannot close it or write in it. Run as root, or
// let in by an access list (checkRestricted), amplop cannot tell such a
// folder from its own. A relative link that stays inside dir, e.g. to a
// folder beside it or to dir itself, is followed, whoever made it, and that
// folder is taken for amplop's: closed, and old files in its tmp deleted. An
// absolute link is refused, wherever it leads ([os.Root]).
func Open(ctx context.Context, dir string, now func() time.Time, logger *slog.Logger) (*Store, error) {
	return open(ctx, dir, now, logger, (*os.File).Sync)
}

// open is [Open] with the store's sync.
func open(
	ctx context.Context, dir string, now func() time.Time, logger *slog.Logger, sync func(*os.File) error,
) (*Store, error) {
	store := &Store{now: now, sync: sync, chmod: (*os.Root).Chmod}
	if err := store.openRoot(dir); err != nil {
		return nil, fmt.Errorf("open content folder %s: %w", dir, err)
	}
	if err := store.prepare(ctx, logger); err != nil {
		store.root.Close() //nolint:errcheck // The store is not used: nothing to lose.
		return nil, fmt.Errorf("prepare amplop's folder %s: %w", store.root.Name(), err)
	}
	return store, nil
}

// openRoot opens [ownFolder] in dir as the store's root, and creates both
// where they are missing.
func (s *Store) openRoot(dir string) error {
	// The name of dir itself is not synced, as that of ownFolder in it is:
	// amplop may have no right to open the folder above dir, and a power cut
	// can lose the name only just after the first start made dir.
	if err := os.MkdirAll(dir, folderMode); err != nil {
		return err
	}
	around, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer around.Close() //nolint:errcheck // Only read and synced: a failed close loses nothing.
	if err := s.makeFolder(around, ownFolder); err != nil {
		return err
	}
	// Another user can put a pipe there, and opening one waits for its writer
	// (fifo(7)). One put there after this look still hangs the start.
	info, err := around.Stat(ownFolder)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is no folder", ownFolder)
	}
	s.root, err = around.OpenRoot(ownFolder)
	return err
}

// prepare closes the store's folder to other users, creates the folders
// every content shares, and proves that a file can move from one to the
// other, which fails when they are on different disks.
func (s *Store) prepare(ctx context.Context, logger *slog.Logger) error {
	restricted, err := s.restrictRoot()
	if err != nil {
		return err
	}
	if restricted {
		// The operator may have opened it on purpose.
		logger.WarnContext(ctx, "content folder was open to other users; closed it", "folder", s.root.Name())
	}
	for _, dir := range []string{tmpFolder, syncedFolder} {
		if err := s.makeFolder(s.root, dir); err != nil {
			return err
		}
	}
	if err := s.writeFile(writeCheck, func(*os.File) error { return nil }); err != nil {
		return err
	}
	// Another copy starting now may have removed it.
	if err := s.root.Remove(writeCheck); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// restrictRoot takes other users' rights to the store's folder away, e.g.
// after a restore that did not keep modes, and reports whether they had
// any. By its mode no other user then enters it, whatever the modes under
// it; a process already inside stays.
func (s *Store) restrictRoot() (bool, error) {
	// A mode that cannot be read counts as open: the steps below then return
	// the reason.
	if s.checkRoot() == nil {
		return false, nil
	}
	if err := s.chmod(s.root, ".", folderMode); err != nil {
		return false, fmt.Errorf("close it to other users: %w", err)
	}
	// Some mounts take a new mode and keep the old, e.g. SMB (mount.cifs(8),
	// "FILE AND DIRECTORY OWNERSHIP AND PERMISSIONS").
	if err := s.checkRoot(); err != nil {
		return false, fmt.Errorf("after closing it: %w; its disk may keep no modes", err)
	}
	return true, nil
}

// checkRoot returns an error if the store's folder is open to a user other
// than its owner, or if its mode cannot be read.
func (s *Store) checkRoot() error {
	info, err := s.root.Stat(".")
	if err != nil {
		return err
	}
	return checkRestricted(info.Mode())
}

// checkRestricted returns an error if mode gives a user other than the owner
// any right. It does not see an access list, which a folder can inherit and
// which can give more rights than the mode shows: Go has no portable way to
// read one.
func checkRestricted(mode fs.FileMode) error {
	if mode.Perm()&^folderMode != 0 {
		return fmt.Errorf("open to other users (mode %#o)", mode.Perm())
	}
	return nil
}

// writeFile creates the file name with what write writes, or replaces it:
// name holds its old content or all of the new, whatever fails. The
// folder that holds name must exist.
func (s *Store) writeFile(name string, write func(*os.File) error) (err error) {
	tmp := path.Join(tmpFolder, rand.Text())
	file, err := s.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			file.Close()       //nolint:errcheck // The write already failed.
			s.root.Remove(tmp) //nolint:errcheck // The sweep deletes what stays.
		}
	}()

	// 1. Write the whole file through to the disk. Renamed before that, it
	// can be empty after a power cut (docs.kernel.org/admin-guide/ext4.html,
	// "auto_da_alloc").
	if err := write(file); err != nil {
		return err
	}
	// Linux dates a file with a clock that lags the one amplop reads by up
	// to a tick, some milliseconds, so a file could look older than it is
	// (docs.kernel.org/filesystems/multigrain-ts.html). The date comes before
	// the sync, so a power cut cannot bring the file back with another age.
	if err := s.root.Chtimes(tmp, time.Time{}, s.now()); err != nil {
		return err
	}
	if err := s.sync(file); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}

	// 2. Give it its name, which replaces any file there in one step
	// (rename(2)).
	if err := s.root.Rename(tmp, name); err != nil {
		return err
	}

	// 3. Write the name through too, before the caller commits the row that
	// names this content.
	return s.syncFolder(s.root, path.Dir(name))
}

// makeFolder creates the folder dir in root, if it is missing, in a folder
// that exists, and writes its name through to the disk.
func (s *Store) makeFolder(root *os.Root, dir string) error {
	if err := root.Mkdir(dir, folderMode); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	// Also for a folder that exists: the write that made it may have failed
	// before this step, or not have reached it yet.
	return s.syncFolder(root, path.Dir(dir))
}

// syncFolder writes the names in the folder dir of root through to the
// disk, which syncing a file does not do (fsync(2)).
func (s *Store) syncFolder(root *os.Root, dir string) error {
	folder, err := root.Open(dir)
	if err != nil {
		return err
	}
	defer folder.Close() //nolint:errcheck // Only synced: a failed close loses nothing.
	return s.sync(folder)
}
