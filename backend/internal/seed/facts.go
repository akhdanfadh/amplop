package seed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// factsFile is the facts' name in the content folder, beside the folder
// amplop makes there.
const factsFile = "seed.json"

// mailFacts say what mail a seeding made. They stay with it, in the content
// folder, for what measures the mail later: no row of the database says
// which archive and which commit made it, or whether it is whole.
type mailFacts struct {
	Numbers
	Addresses     []string   `json:"addresses"`     // of the members, who sign in with them
	Files         int        `json:"files"`         // content files, of every member
	ArchiveSHA256 string     `json:"archiveSha256"` // of the archive the text is from; empty for [MadeUpWords]
	MailSHA256    string     `json:"mailSha256"`    // of the mail as its last change leaves it, also while that one is unfinished ([sumMail])
	Commit        string     `json:"commit"`        // the tool's that made the last change, or the seeding when there is none; it makes all of this mail
	StartedAt     time.Time  `json:"startedAt"`     // in UTC, as finishedAt
	FinishedAt    *time.Time `json:"finishedAt"`    // null while unfinished
	Changes       int        `json:"changes"`       // how often every message changed since
	ChangedAt     *time.Time `json:"changedAt"`     // when the last change ended; null without one
	Changing      bool       `json:"changing"`      // while the next change is unfinished
	FirstDay      time.Time  `json:"firstDay"`      // of the mail's dates
	LastDay       time.Time  `json:"lastDay"`
}

// round returns the round of the mail that f's sum is of.
func (f *mailFacts) round() int {
	if f.Changing {
		return f.Changes + 1
	}
	return f.Changes
}

// words returns whose words the mail is made of.
func (f *mailFacts) words() Words {
	if f.ArchiveSHA256 == "" {
		return MadeUpWords
	}
	return ArchiveWords
}

// verify returns [errOtherMail] unless boxes make the mail f's sum is of.
func (f *mailFacts) verify(ctx context.Context, boxes []*mailbox) error {
	sum, err := sumMail(ctx, boxes, f.round())
	if err != nil {
		return err
	}
	if sum != f.MailSHA256 {
		return errOtherMail
	}
	return nil
}

// ownFiles are the files the tool keeps in the content folder.
type ownFiles struct {
	folder string
	// sync writes a file or a folder through to the disk; a test replaces
	// it to see the order or to fail it.
	sync func(*os.File) error
}

// readFacts returns the saved facts, or nil if there are none.
func (o ownFiles) readFacts() (*mailFacts, error) {
	raw, err := os.ReadFile(filepath.Join(o.folder, factsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the seeding's facts: %w", err)
	}
	var facts mailFacts
	if err := json.Unmarshal(raw, &facts); err != nil {
		return nil, fmt.Errorf("read the seeding's facts in %s: %w", factsFile, err)
	}
	return &facts, nil
}

// saveFacts saves facts, whole or not at all.
func (o ownFiles) saveFacts(facts mailFacts) error {
	raw, err := json.MarshalIndent(facts, "", "  ")
	if err != nil {
		return fmt.Errorf("save the seeding's facts: %w", err)
	}
	if err := o.save(factsFile, append(raw, '\n')); err != nil {
		return fmt.Errorf("save the seeding's facts: %w", err)
	}
	return nil
}

// save writes raw to the file name, so that a stopped run leaves the old
// file or the new one. It returns once the file is on the disk: what the
// caller writes next, e.g. content, then never outlives it in a power cut.
func (o ownFiles) save(name string, raw []byte) error {
	file := filepath.Join(o.folder, name)

	// 1. The bytes, under another name. Renamed before they are on the disk,
	// the file can be empty after a power cut
	// (docs.kernel.org/admin-guide/ext4.html, "auto_da_alloc"). The name is
	// one nobody can prepare, and the file new and only its owner's
	// ([os.CreateTemp]): in a folder others can write, one that waits there
	// would keep its own mode, and a link would lead the password out.
	unfinished, err := os.CreateTemp(o.folder, name+".*")
	if err != nil {
		return err
	}
	_, err = unfinished.Write(raw)
	err = errors.Join(err, o.sync(unfinished), unfinished.Close())

	// 2. The name, which is in the folder and not in the file (fsync(2)).
	if err == nil {
		err = os.Rename(unfinished.Name(), file)
	}
	if err != nil {
		// No later save would replace it, since each has a name of its own.
		return errors.Join(err, os.Remove(unfinished.Name()))
	}
	return o.syncFolder()
}

// syncFolder returns once the names in the folder are on the disk.
func (o ownFiles) syncFolder() error {
	opened, err := os.Open(o.folder)
	if err != nil {
		return err
	}
	return errors.Join(o.sync(opened), opened.Close())
}
