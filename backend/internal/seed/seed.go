// Package seed fills an empty amplop with made-up members and mail, to
// measure amplop on.
package seed

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identitystore"
	"amplop/internal/identity/registration"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailstore"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/messagecontent/folder"
	"amplop/internal/mail/provider"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// writers is how many messages' content is stored at once. On the 4 slow
// cores of an Intel N100, 16 took a quarter of the time of 1, and 32 no less
// than 16 (measured 2026-12-27).
const writers = 16

// Numbers are how much mail a seeding makes.
type Numbers struct {
	Members  int   `json:"members"`
	Messages int   `json:"messagesPerMember"`
	Bytes    int64 `json:"bytesPerMember"` // of content, before amplop compresses it
}

// noJobs saves none of the jobs that connecting an account and changing its
// synced mail ask for: a worker would index each message by itself, where
// one amplop rebuild-search indexes them all. Any other job panics, since a
// seeding asks for none.
type noJobs struct{ mailstore.Jobs }

func (noJobs) EnqueueSync(context.Context, pgx.Tx, int64) (bool, error) { return true, nil }

func (noJobs) EnqueueSearchIndexing(context.Context, pgx.Tx, memberid.ID, []uuid.UUID) error {
	return nil
}

// Settings are what a [Seeder] works with beside the database.
type Settings struct {
	ContentFolder string
	Archive       Source // of the texts of [ArchiveWords]; the zero value when there is none
	Commit        string // the tool's, for the facts of the mail
	Now           func() time.Time
	Progress      io.Writer // a line for each step
}

// Seeder writes made-up members and mail to one database and one content
// folder. Its caller keeps every other Seeder away from the two meanwhile: a
// second one would replace the password of the members the first one makes.
type Seeder struct {
	settings   Settings
	files      ownFiles
	identities *identitystore.DB
	mail       *mailstore.DB
	content    *folder.Store // from openContent on
	hashes     *passwordhash.Budget
	// batch is how many messages one transaction saves; a test makes it
	// smaller, so that it needs fewer messages for several.
	//
	// 500 takes as long as 2,000, and 50 takes 8 of 100 longer (4,000
	// messages on a MacBook, 2026-12-27). A stopped seeding or change
	// repeats at most one batch, so of equally fast ones the smaller.
	batch int
}

// New returns a [Seeder] of the database of pool, with settings.
func New(pool *pgxpool.Pool, settings Settings) (*Seeder, error) {
	if settings.Commit == "" {
		return nil, errNoCommit
	}
	return &Seeder{
		settings:   settings,
		files:      ownFiles{folder: settings.ContentFolder, sync: (*os.File).Sync},
		identities: identitystore.New(pool, nil), // Making a member asks for no job.
		mail:       mailstore.New(pool, noJobs{}),
		hashes:     passwordhash.NewBudget(0), //nolint:forbidigo // The tool is a process of its own, with no identity.New.
		batch:      500,
	}, nil
}

var errNoCommit = errors.New("this build does not know its commit, which the facts of the mail need: build it as measure/README.md says")

// ErrNoArchive means that mail of the archive's words is asked for, and
// [Settings.Archive] is not set.
var ErrNoArchive = errors.New("no archive to take the words of the mail from")

var (
	// Errors for a stack that is not the tool's, or holds other mail of it: a
	// run never adds to mail it does not make.

	errHasMembers = errors.New("this database has members that no seeding made: seed only a new stack, with a new content folder")
	errOtherMail  = errors.New("this stack holds other seeded mail, or part of it: wipe the stack, its content folder too, and seed again")

	// errNotSeeded refuses a change of mail that is not whole: the facts count
	// the changes of all of it together.
	errNotSeeded = errors.New("this stack holds no finished seeding to change")

	// errMidChange refuses a seeding while messages from before and after a
	// change stand side by side: it would end with facts of whole mail.
	errMidChange = errors.New("a change of the mail was stopped: ask for it again first, and it goes on")
)

// source returns where the texts of words are from, or [ErrNoArchive].
func (s *Seeder) source(words Words) (Source, error) {
	if words == MadeUpWords {
		return madeUpWords(), nil
	}
	if s.settings.Archive.Read == nil {
		return Source{}, ErrNoArchive
	}
	return s.settings.Archive, nil
}

// openContent opens amplop's own folder in the content folder, and makes it
// where it is missing.
func (s *Seeder) openContent(ctx context.Context) error {
	content, err := folder.Open(ctx, s.settings.ContentFolder, s.settings.Now, slog.New(slog.DiscardHandler))
	if err != nil {
		return err
	}
	s.content = content
	return nil
}

// check returns the facts of the mail the stack holds, nil for a new stack,
// and only the numbers, the sum, and the sum's round of mail whose database
// is gone. It returns an error for a stack that holds anything else. It
// changes nothing.
func (s *Seeder) check(ctx context.Context) (*mailFacts, error) {
	facts, err := s.files.readFacts()
	if err != nil {
		return nil, err
	}
	members, err := s.mail.UserIDs(ctx)
	if err != nil {
		return nil, err
	}
	if len(members) == 0 {
		if facts == nil {
			return nil, nil
		}
		// The database was wiped since, or the seeding stopped before its
		// first member. The same mail replaces the files that are left, each
		// under its own name, if the accounts get the same IDs again; else
		// amplop's cleanup deletes them, since no row names them. Other mail
		// would always leave some behind.
		return &mailFacts{Numbers: facts.Numbers, MailSHA256: facts.MailSHA256, Changes: facts.round()}, nil
	}
	if facts == nil {
		return nil, errHasMembers
	}

	// The facts can be of another database: make services-wipe deletes the
	// database and leaves the content folder.
	_, err = s.identities.ReadCredentials(ctx, address(0))
	if errors.Is(err, account.ErrUserNotFound) {
		return nil, errHasMembers
	}
	if err != nil {
		return nil, err
	}
	return facts, nil
}

// Fill makes the mail of numbers from words, or returns [ErrNoArchive]
// before it makes anything. It goes on where an earlier Fill with the same
// numbers was stopped. Once that one finished it changes nothing, unless the
// database is older than the facts: it then brings the mail to the changes
// they count. A stack that holds anything else it refuses, and changes
// nothing there: members no seeding made, mail of other numbers, or a
// stopped change before it reads the texts; other mail of the same numbers,
// a password that is not the members', or a member who joined a new stack
// meanwhile, after.
func (s *Seeder) Fill(ctx context.Context, numbers Numbers, words Words) error {
	from, err := s.source(words)
	if err != nil {
		return err
	}
	facts, err := s.check(ctx)
	if err != nil {
		return err
	}
	if facts != nil && facts.Numbers != numbers {
		return errOtherMail
	}
	if facts != nil && facts.Changing {
		return errMidChange
	}
	boxes, made, err := s.plan(numbers, from)
	if err != nil {
		return err
	}
	if facts != nil {
		if err := facts.verify(ctx, boxes); err != nil {
			return err
		}
	}
	var password sensitive.Text
	starts := facts == nil || facts.StartedAt.IsZero()
	if starts {
		made.MailSHA256, err = sumMail(ctx, boxes, 0)
		if err != nil {
			return err
		}
		// Again, since reading and summing took long: someone may have
		// registered in between.
		members, err := s.mail.UserIDs(ctx)
		if err != nil {
			return err
		}
		if len(members) > 0 {
			return errHasMembers
		}
	} else {
		password, err = s.password(ctx)
		if err != nil {
			return err
		}
	}
	// Only once nothing refuses the stack any more: it makes a folder there.
	if err := s.openContent(ctx); err != nil {
		return err
	}
	if starts {
		made.StartedAt = s.settings.Now().UTC()
		facts = &made
		// 1. Before the first member: a stopped seeding is then told from
		// a real install's members.
		if err := s.files.saveFacts(*facts); err != nil {
			return err
		}
		// Only here, where no member exists yet: a later password would
		// open none of those made before it. It is not read back from the
		// folder, where others may be able to put a file of theirs.
		password, err = s.files.newPassword()
		if err != nil {
			return err
		}
	}

	// 2. Every member, then their mail.
	if err := s.makeMembers(ctx, boxes, password); err != nil {
		return err
	}
	if err := s.write(ctx, boxes, facts.Changes); err != nil {
		return err
	}
	fmt.Fprintf(s.settings.Progress, "Each member's password: %s\n", password.Reveal()) //nolint:errcheck // Progress alone.
	if facts.FinishedAt != nil {
		return nil
	}

	// 3. After the last write, so finished facts always name whole mail.
	finished := s.settings.Now().UTC()
	facts.FinishedAt = &finished
	return s.files.saveFacts(*facts)
}

// Change changes every message a finished [Seeder.Fill] made: it adds a word
// to the subject, another on each call, and turns around the words of each
// line of the text, which the next call turns back. Each message keeps its
// ID and each part its size. A rebuild of the search index then has every
// message to do again. A call after a stopped one finishes that one. The
// words are the seeding's: [ErrNoArchive] means that those are the archive's.
// Any other stack it refuses, and changes nothing there: members no seeding
// made, no finished seeding, or a saved password that is not the members'
// before it reads the texts; mail, or a stopped change, that this tool makes
// in another way, after.
func (s *Seeder) Change(ctx context.Context) error {
	facts, err := s.check(ctx)
	if err != nil {
		return err
	}
	if facts == nil || facts.FinishedAt == nil {
		return errNotSeeded
	}
	// The database can be of an earlier seeding than the facts, e.g. a backup
	// restored since: the saved password then opens no member of it. A missing
	// one tells nothing, and a change needs none.
	password, err := s.files.password()
	if err == nil {
		opens, err := s.opensFirst(ctx, password)
		if err != nil {
			return err
		}
		if !opens {
			return errOtherMail
		}
	} else if !errors.Is(err, errNoPassword) {
		return err
	}
	from, err := s.source(facts.words())
	if err != nil {
		return err
	}
	boxes, _, err := s.plan(facts.Numbers, from)
	if err != nil {
		return err
	}
	changed, err := sumMail(ctx, boxes, facts.Changes+1)
	if err != nil {
		return err
	}
	if err := facts.verify(ctx, boxes); err != nil {
		return err
	}
	// Only once nothing refuses the stack any more: it can make a folder.
	if err := s.openContent(ctx); err != nil {
		return err
	}

	// 1. Before the first file changes: a stopped change is then told from
	// whole mail, and goes on only as the change it was. The database cannot
	// tell, since a batch's files change before its rows. The commit goes with
	// the sum: this tool makes that mail, which an older one may not.
	facts.Changing, facts.MailSHA256, facts.Commit = true, changed, s.settings.Commit
	if err := s.files.saveFacts(*facts); err != nil {
		return err
	}

	// 2. Every message.
	if err := s.write(ctx, boxes, facts.Changes+1); err != nil {
		return err
	}

	// 3. After the last write.
	ended := s.settings.Now().UTC()
	facts.ChangedAt = &ended
	facts.Changes++
	facts.Changing = false
	return s.files.saveFacts(*facts)
}

// plan returns the mail of numbers from the texts of from, and the facts it
// makes true but for its sum.
func (s *Seeder) plan(numbers Numbers, from Source) ([]*mailbox, mailFacts, error) {
	fmt.Fprintln(s.settings.Progress, "Reading the texts.") //nolint:errcheck // Progress alone.
	texts, err := from.Read()
	if err != nil {
		return nil, mailFacts{}, err
	}
	facts := mailFacts{Numbers: numbers, ArchiveSHA256: from.SHA256, FirstDay: firstDay, LastDay: lastDay, Commit: s.settings.Commit}
	boxes := make([]*mailbox, numbers.Members)
	for member := range boxes {
		box, err := newMailbox(member, numbers, texts)
		if err != nil {
			return nil, mailFacts{}, err
		}
		boxes[member] = box
		facts.Files += box.files
		facts.Addresses = append(facts.Addresses, address(member))
	}
	return boxes, facts, nil
}

// newMailbox returns member's mail of numbers.
func newMailbox(member int, numbers Numbers, texts []Text) (*mailbox, error) {
	box := &mailbox{
		member: member,
		plan:   planMailbox(member, numbers.Messages),
		texts:  texts,
		// Members share as few texts as their number allows.
		offset: member * (len(texts) / numbers.Members),
	}
	// The texts' bytes decide what is left for the attachments.
	var held int64
	for n := range box.plan {
		_, contents := box.bodies(n)
		for _, text := range contents {
			held += text.size
		}
		box.files += len(contents) + len(box.plan[n].attachments)
	}
	return box, scale(box.plan, numbers.Bytes-held)
}

// write brings every member's mail to round, how often every message
// changed.
func (s *Seeder) write(ctx context.Context, boxes []*mailbox, round int) error {
	for _, box := range boxes {
		box.round = round
		owner, err := s.identities.ReadCredentials(ctx, address(box.member))
		if err != nil {
			return err
		}
		accountID, err := s.ensureAccount(ctx, owner.User.ID, address(box.member))
		if err != nil {
			return err
		}
		if err := s.writeMailbox(ctx, box, accountID); err != nil {
			return err
		}
		fmt.Fprintf(s.settings.Progress, "%s: %d messages.\n", address(box.member), len(box.plan)) //nolint:errcheck // Progress alone.
	}
	return nil
}

// password returns the saved password of the made members, of whom the
// first exists. It returns [errNoPassword] when the file is gone or does not
// open that member, e.g. since it was cut short.
func (s *Seeder) password(ctx context.Context) (sensitive.Text, error) {
	password, err := s.files.password()
	if err != nil {
		return sensitive.Text{}, err
	}
	opens, err := s.opensFirst(ctx, password)
	if err != nil {
		return sensitive.Text{}, err
	}
	if !opens {
		return sensitive.Text{}, errNoPassword
	}
	return password, nil
}

// opensFirst reports whether password is that of the first member, who
// exists.
func (s *Seeder) opensFirst(ctx context.Context, password sensitive.Text) (bool, error) {
	first, err := s.identities.ReadCredentials(ctx, address(0))
	if err != nil {
		return false, err
	}
	opens, err := first.PasswordHash.Verify(ctx, s.hashes, password)
	if err != nil {
		return false, fmt.Errorf("compare the members' password: %w", err)
	}
	return opens, nil
}

// makeMembers makes the member of each of boxes who is not there yet, with
// password.
func (s *Seeder) makeMembers(ctx context.Context, boxes []*mailbox, password sensitive.Text) error {
	for _, box := range boxes {
		email := address(box.member)
		_, err := s.identities.ReadCredentials(ctx, email)
		if err == nil {
			continue
		}
		if !errors.Is(err, account.ErrUserNotFound) {
			return err
		}
		hash, err := passwordhash.New(ctx, s.hashes, password)
		if err != nil {
			return fmt.Errorf("hash the members' password: %w", err)
		}
		// The zero hash is no registration link's, and the state that says so
		// is not looked at: the tool makes its members whether or not anyone
		// may register.
		if _, err := s.identities.CompleteRegistration(ctx, [sha256.Size]byte{}, email, func(registration.CompleteState) (registration.CompleteChange, error) {
			return registration.CompleteChange{PasswordHash: hash, At: s.settings.Now()}, nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// noToken stands where an account's encrypted refresh token would. Its key ID
// has the form of one but is no key's ([encryption.New]), so nothing ever
// opens it. A start asks for no such key, since each account it is given to
// needs a reconnect.
var noToken = encryption.SealedFrom("0000000000000000", []byte("seeded, no token"))

// ensureAccount returns the ID of owner's connected account, made if there
// is none, and marks it as needing a reconnect, so no schedule syncs it.
// amplop marks no account in the transaction that makes it, so a new one is
// without the mark for a moment.
func (s *Seeder) ensureAccount(ctx context.Context, owner memberid.ID, email string) (int64, error) {
	saved, err := s.mail.ListConnectedAccounts(ctx, owner)
	if err != nil {
		return 0, err
	}
	var id int64
	for _, stored := range saved {
		if stored.Email == email {
			id = stored.ID
		}
	}
	if id == 0 {
		made, err := s.mail.InsertConnectedAccount(ctx, connectedaccount.NewAccount{
			UserID: owner, Provider: provider.Gmail, Email: email, Subject: "seeded", CreatedAt: s.settings.Now(),
		}, func(int64) encryption.Sealed { return noToken })
		if err != nil {
			return 0, err
		}
		id = made.ID
	}
	// Also for a saved one: the seeding may have stopped between the two.
	if err := s.mail.MarkConnectedAccountReconnect(ctx, id, noToken, s.settings.Now()); err != nil {
		return 0, err
	}
	return id, nil
}

// writeMailbox brings accountID, box's account, to box's round.
//
// DESIGN: The database alone says how far a stopped seeding came. The
// account's sync position holds the round and how many messages are saved
// in it, written in the transaction that saves them, and a message whose
// content is not stored yet has no parts. So each turn first stores the
// content of the messages that have none, then saves the next ones.
func (s *Seeder) writeMailbox(ctx context.Context, box *mailbox, accountID int64) error {
	every := messagecontent.DueFilter{Since: firstDay, FailedSince: s.settings.Now()}
	for {
		due, err := s.mail.MessagesNeedingBodies(ctx, accountID, every, s.batch)
		if err != nil {
			return err
		}
		if len(due) > 0 {
			if err := s.storeContent(ctx, box, due); err != nil {
				return err
			}
			continue
		}
		done, err := s.saveNext(ctx, box, accountID)
		if err != nil || done {
			return err
		}
	}
}

// position is where an account's seeding stands: how many messages, oldest
// first, are saved in round.
type position struct{ round, saved int }

const positionFormat = "round %d, %d saved"

func (p position) String() string { return fmt.Sprintf(positionFormat, p.round, p.saved) }

// parsePosition returns the position in the text [position.String] wrote,
// or the start for an account that has none yet.
func parsePosition(text string) (position, error) {
	var p position
	if text == "" {
		return p, nil
	}
	if _, err := fmt.Sscanf(text, positionFormat, &p.round, &p.saved); err != nil {
		return position{}, fmt.Errorf("read how far the seeding came: %w", err)
	}
	return p, nil
}

// saveNext saves the next messages of box in its round, and reports whether
// none was left. A new message is saved without its content, since amplop
// gives it its ID here; a changed one has its content replaced first.
func (s *Seeder) saveNext(ctx context.Context, box *mailbox, accountID int64) (done bool, err error) {
	_, err = s.mail.UpdateSyncedMail(ctx, accountID, func(state mailsync.SyncState) (mailsync.Change, error) {
		at, err := parsePosition(state.Position)
		if err != nil {
			return mailsync.Change{}, err
		}
		if at.round < box.round {
			at = position{round: box.round}
		}
		if at.saved == len(box.plan) {
			done = true
			return mailsync.Change{State: state}, nil
		}

		next := position{round: box.round, saved: min(at.saved+s.batch, len(box.plan))}
		change := mailsync.Change{Mailboxes: mailboxes()}
		for n := at.saved; n < next.saved; n++ {
			change.Saved = append(change.Saved, box.message(n))
		}
		if box.round > 0 {
			if err := s.replaceTexts(ctx, box, accountID, at.saved, next.saved); err != nil {
				return mailsync.Change{}, err
			}
		}
		now := s.settings.Now()
		// The state a finished full sync leaves.
		change.State = mailsync.SyncState{Status: mailsync.StatusComplete, Position: next.String(), Generation: 1, LastSyncedAt: &now}
		return change, nil
	})
	return done, err
}

// replaceTexts stores the texts of box's messages from number first up to
// end, end left out, over what the round before stored.
func (s *Seeder) replaceTexts(ctx context.Context, box *mailbox, accountID int64, first, end int) error {
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(writers)
	for n := first; n < end; n++ {
		group.Go(func() error {
			_, contents := box.bodies(n)
			return s.put(ctx, accountID, contents)
		})
	}
	return group.Wait()
}

// put stores contents for accountID.
func (s *Seeder) put(ctx context.Context, accountID int64, contents []content) error {
	for _, c := range contents {
		if err := s.content.Put(ctx, messagecontent.Ref{Account: accountID, ID: c.id}, c.bytes); err != nil {
			return err
		}
	}
	return nil
}

// storeContent stores the content of box's messages in due, then saves the
// parts that name it.
func (s *Seeder) storeContent(ctx context.Context, box *mailbox, due []messagecontent.Message) error {
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(writers)
	for _, message := range due {
		group.Go(func() error {
			n, err := numberOf(message.ProviderID)
			if err != nil {
				return err
			}
			root, contents, err := box.parts(n)
			if err != nil {
				return err
			}
			if err := s.put(ctx, message.AccountID, contents); err != nil {
				return err
			}
			_, err = s.mail.SaveMessageParts(ctx, message.AccountID, message.ID, root)
			return err
		})
	}
	return group.Wait()
}

// providerID returns the provider's ID of message n, as Gmail writes one:
// 16 hexadecimal digits.
func providerID(n int) string { return fmt.Sprintf("%016x", n+1) }

// numberOf returns the number of the message whose [providerID] is id.
func numberOf(id string) (int, error) {
	n, err := strconv.ParseInt(id, 16, 64)
	if err != nil {
		return 0, fmt.Errorf("read a seeded message's number: %w", err)
	}
	return int(n) - 1, nil
}
