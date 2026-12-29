package seed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/provider"
	"amplop/internal/util/encryption"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// nth returns a function that calls stop when it is called for the n-th time.
func nth(n int, stop func()) func() {
	var calls atomic.Int64
	return func() {
		if calls.Add(1) == int64(n) {
			stop()
		}
	}
}

// counted returns the machine's clock, which calls count at each reading.
// A seeding reads its clock once as it opens the content folder, before each
// write of a time, e.g. a member's, and for each file it stores.
func counted(count func()) func() time.Time {
	return func() time.Time {
		count()
		return microtime.Now()
	}
}

// A seeding that stops leaves no trace in the mail: asked again it goes on,
// and ends with the mail of one that never stopped. Its facts name a finished
// seeding only once the mail is whole.
func TestFillStopped(t *testing.T) {
	t.Parallel()
	whole := seededStack(t)
	want := whole.mail(t)

	for name, test := range map[string]struct {
		// seeder returns the seeder of a run, which calls stop where it is to
		// end, after so many runs were stopped.
		seeder func(t *testing.T, s stack, stops int, stop func()) *Seeder
		// enough reports whether so many stops, the last with so many
		// accounts made, reach each step.
		enough func(stops, accounts int) bool
	}{
		// After its first answer of the database, then at its first reading of
		// the clock, then after its second answer, and so on.
		"at an ever later step": {
			seeder: func(t *testing.T, s stack, stops int, stop func()) *Seeder {
				t.Helper()
				count := nth(stops/2+1, stop)
				if stops%2 == 0 {
					s.answered.call.Store(&count)
					return s.seeder(t, microtime.Now)
				}
				return s.seeder(t, counted(count))
			},
			enough: func(_, accounts int) bool { return accounts == little.Members },
		},
		// The steps between two transactions, which the other row can pass.
		"each time it made an account or saved how far it came": {
			seeder: func(t *testing.T, s stack, _ int, stop func()) *Seeder {
				t.Helper()
				reader := s.reader(t)
				before := progress(t, reader)
				moved := func() {
					if progress(t, reader) != before {
						stop()
					}
				}
				s.answered.call.Store(&moved)
				return s.seeder(t, microtime.Now)
			},
			enough: func(stops, _ int) bool {
				return stops == little.Members+little.Members*little.Messages/testBatch
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Given a new stack.
			s := newStack(t)

			// When a seeding of it is stopped and asked for again, until one
			// comes to its end.
			stops, accounts := 0, 0
			for {
				ctx, stop := context.WithCancel(t.Context())
				err := test.seeder(t, s, stops, stop).Fill(ctx, little, ArchiveWords)
				stop()
				s.answered.call.Store(nil)
				if err == nil {
					break
				}
				require.ErrorIs(t, err, context.Canceled)
				facts, err := s.seeder(t, microtime.Now).files.readFacts()
				require.NoError(t, err)
				require.True(t, facts == nil || facts.FinishedAt == nil, "a stopped seeding is said to be finished")
				require.NoError(t, s.db.QueryRow(t.Context(), "SELECT count(*) FROM connected_accounts").Scan(&accounts))
				stops++
			}

			// Then it holds the mail of one that never stopped, each member's as
			// large as asked, and no file that no row names. No schedule syncs an
			// account, since each needs a reconnect.
			assert.True(t, test.enough(stops, accounts), "stops: %d, accounts at the last: %d", stops, accounts)
			mail := s.mail(t)
			assert.Equal(t, want, mail)
			require.Len(t, mail, little.Members*little.Messages)
			files, bytes := 0, map[string]int64{}
			for name, message := range mail {
				require.NotEmpty(t, message.Parts, name)
				for _, part := range message.Parts {
					if part.Content != "" {
						files++
						member, _, _ := strings.Cut(name, " ")
						bytes[member] += part.Row.Size
						assert.Len(t, part.Content, int(part.Row.Size), "%s", name)
					}
				}
			}
			facts, err := s.seeder(t, microtime.Now).files.readFacts()
			require.NoError(t, err)
			assert.Equal(t, facts.Files, files)
			assert.Len(t, s.contentFiles(t), files)
			assert.Equal(t, map[string]int64{address(0): little.Bytes, address(1): little.Bytes}, bytes)
			assert.NotNil(t, facts.FinishedAt)
			var synced int
			require.NoError(t, s.db.QueryRow(t.Context(), "SELECT count(*) FROM connected_accounts WHERE needs_reconnect_since IS NULL").Scan(&synced))
			assert.Zero(t, synced, "accounts that need no reconnect")
		})
	}
}

// errNotRead is the error of [notRead], an archive that cannot be read.
var errNotRead = errors.New("no archive")

var notRead = Source{SHA256: testArchive, Read: func() ([]Text, error) { return nil, errNotRead }}

// otherTexts make other mail of the same numbers than [littleTexts].
var otherTexts = madeUp(210)[10:]

// fillUntil returns what leaves the mail of [little] in a stack as a seeding
// stopped at its reading number last of the clock does. At the second, no
// member is saved yet; at the fourth the first alone is; at the fifth both
// are, and no account; at the fifteenth the first account's first messages
// are.
func fillUntil(last int) func(t *testing.T, s stack) {
	return func(t *testing.T, s stack) {
		t.Helper()
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		require.ErrorIs(t, s.seeder(t, counted(nth(last, stop))).Fill(ctx, little, ArchiveWords), context.Canceled)
	}
}

// addMember saves a member no seeding made.
func (s stack) addMember(t *testing.T, email string) {
	t.Helper()
	_, err := s.db.Exec(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ($1, 'x', 'member', now())", email)
	require.NoError(t, err)
}

// A seeding writes only to a new stack, or to one that holds its own mail.
// On any other it says why and changes nothing, and does so before it reads
// the archive where the stack alone tells.
func TestFillRefused(t *testing.T) {
	t.Parallel()
	other := Numbers{Members: little.Members, Messages: little.Messages + 1, Bytes: little.Bytes}
	nothing := func(*testing.T, stack) {}
	for name, c := range map[string]struct {
		on      func(*testing.T) stack
		given   func(t *testing.T, s stack)
		numbers Numbers
		from    Source
		want    error
	}{
		"members and no facts": {
			on: newStack, given: func(t *testing.T, s stack) { s.addMember(t, "someone@example.com") },
			numbers: little, from: notRead, want: errHasMembers,
		},
		"the facts of another database beside its members": {
			on:      func(t *testing.T) stack { return newStackOn(t, seededStack(t).folder) },
			given:   func(t *testing.T, s stack) { s.addMember(t, "someone@example.com") },
			numbers: little, from: notRead, want: errHasMembers,
		},
		"facts that can't be read": {
			on: newStack, given: func(t *testing.T, s stack) {
				require.NoError(t, os.Symlink(factsFile, filepath.Join(s.folder, factsFile)))
			},
			numbers: little, from: notRead, want: syscall.ELOOP,
		},
		"other numbers, with members": {
			on: seededStack, given: nothing, numbers: other, from: notRead, want: errOtherMail,
		},
		"other numbers, before the first member": {
			on: newStack, given: fillUntil(2), numbers: other, from: notRead, want: errOtherMail,
		},
		"other mail of the same numbers, with members": {
			on: seededStack, given: nothing, numbers: little, from: reading(otherTexts), want: errOtherMail,
		},
		"other mail of the same numbers, before the first member": {
			on: newStack, given: fillUntil(2), numbers: little, from: reading(otherTexts), want: errOtherMail,
		},
		"mail this tool changes in another way": {
			on: seededStack, given: changedOtherwise(1, false), numbers: little, from: reading(littleTexts), want: errOtherMail,
		},
		"an archive that is not the one": {
			on: newStack, given: nothing, numbers: little, from: notRead, want: errNotRead,
		},
		"numbers no mailbox can have": {
			on: newStack, given: nothing, numbers: Numbers{Members: 1, Messages: 30, Bytes: 1}, from: reading(littleTexts), want: errTextAlone,
		},
		"no password, after a finished seeding": {
			on: seededStack, given: func(t *testing.T, s stack) {
				require.NoError(t, os.Remove(filepath.Join(s.folder, passwordFile)))
			},
			numbers: little, from: reading(littleTexts), want: errNoPassword,
		},
		// The member that is missing must not get the short one.
		"a password one character short, between two members": {
			on: newStack, given: func(t *testing.T, s stack) {
				fillUntil(4)(t, s)
				require.Equal(t, []string{address(0)}, s.column(t, "SELECT email FROM users"), "the members made before the stop")
				password := filepath.Join(s.folder, passwordFile)
				saved, err := os.Stat(password)
				require.NoError(t, err)
				require.NoError(t, os.Truncate(password, saved.Size()-1))
			},
			numbers: little, from: reading(littleTexts), want: errNoPassword,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := c.on(t)
			c.given(t, s)
			seeder := s.seeder(t, microtime.Now)
			seeder.settings.Archive = c.from
			before := s.state(t)

			err := seeder.Fill(t.Context(), c.numbers, ArchiveWords)

			require.ErrorIs(t, err, c.want)
			assert.Equal(t, before, s.state(t))
		})
	}
}

// Reading the archive and planning take minutes. Whoever registers meanwhile
// stays the only member, and nothing of the tool's is left beside them.
func TestFillMemberMeanwhile(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	seeder := s.seeder(t, microtime.Now)
	seeder.settings.Archive.Read = func() ([]Text, error) {
		s.addMember(t, "someone@example.com")
		return littleTexts, nil
	}

	err := seeder.Fill(t.Context(), little, ArchiveWords)

	require.ErrorIs(t, err, errHasMembers)
	assert.Equal(t, []string{"someone@example.com"}, s.column(t, "SELECT email FROM users"))
	assert.NoFileExists(t, filepath.Join(s.folder, factsFile))
	assert.NoFileExists(t, filepath.Join(s.folder, passwordFile))
}

// A database that goes away while the archive is read ends the seeding with
// its error, before a file of the tool's is written.
func TestFillDatabaseGone(t *testing.T) {
	t.Parallel()
	for name, on := range map[string]func(*testing.T) stack{"a new stack": newStack, "a seeded stack": seededStack} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := on(t)
			before := namesIn(t, s.folder)
			seeder := s.seeder(t, microtime.Now)
			seeder.settings.Archive.Read = func() ([]Text, error) {
				s.db.Close()
				return littleTexts, nil
			}

			err := seeder.Fill(t.Context(), little, ArchiveWords)

			require.ErrorContains(t, err, "closed pool")
			assert.Equal(t, before, namesIn(t, s.folder))
		})
	}
}

// The members get the password the tool made and prints, never one another
// user who can write to the folder puts there in between.
func TestFillPasswordReplaced(t *testing.T) {
	t.Parallel()

	// Given another's password, in the file's place once the file is saved.
	s := newStack(t)
	seeder := s.seeder(t, microtime.Now)
	theirs := sensitive.NewText("known to another user")
	saved := filepath.Join(s.folder, passwordFile)
	made := ""
	seeder.files.sync = func(file *os.File) error {
		raw, err := os.ReadFile(saved)
		if made == "" && err == nil {
			made = string(raw)
			require.NoError(t, os.WriteFile(saved+".theirs", []byte(theirs.Reveal()), 0o600))
			require.NoError(t, os.Rename(saved+".theirs", saved))
		}
		return file.Sync()
	}
	var printed strings.Builder
	seeder.settings.Progress = &printed

	// When the stack is seeded.
	require.NoError(t, seeder.Fill(t.Context(), little, ArchiveWords))

	// Then theirs opens no member, and the printed one does.
	require.NotEmpty(t, made)
	assert.Contains(t, printed.String(), "Each member's password: "+made+"\n")
	for member := range little.Members {
		credentials, err := seeder.identities.ReadCredentials(t.Context(), address(member))
		require.NoError(t, err)
		for password, want := range map[string]bool{theirs.Reveal(): false, made: true} {
			opens, err := credentials.PasswordHash.Verify(t.Context(), seeder.hashes, sensitive.NewText(password))
			require.NoError(t, err)
			assert.Equal(t, want, opens, address(member))
		}
	}
}

// The rows a mailbox's lists rest on are those a finished sync of a Gmail
// account leaves: which mailbox is the inbox, which label is in another, and
// that nothing is left to fetch.
func TestFillRows(t *testing.T) {
	t.Parallel()
	s := seededStack(t)

	for name, c := range map[string]struct {
		query string
		want  []string
	}{
		"mailboxes with a role": {
			"SELECT DISTINCT provider_mailbox_id || ' ' || role FROM mailboxes WHERE role IS NOT NULL ORDER BY 1",
			[]string{"DRAFT drafts", "IMPORTANT important", "INBOX inbox", "SENT sent", "SPAM junk", "TRASH trash"},
		},
		"labels in another": {
			"SELECT DISTINCT provider_parent_id || ' ' || name FROM mailboxes WHERE provider_parent_id IS NOT NULL AND is_label ORDER BY 1",
			[]string{"Label_Work Invoices", "Label_Work Projects"},
		},
		"each account's synchronization": {
			"SELECT concat_ws(' ', status, sync_generation, last_synced_at IS NOT NULL) FROM sync_states",
			[]string{"complete 1 t", "complete 1 t"},
		},
	} {
		assert.Equal(t, c.want, s.column(t, c.query), name)
	}
}

// Each account has the mailboxes that the mail's sum is of, field by field.
func TestFillMailboxes(t *testing.T) {
	t.Parallel()

	// Given seeded mail.
	s := seededStack(t)

	// When its mailboxes are read, one account's after the other's.
	rows, err := s.db.Query(t.Context(), `
		SELECT provider_mailbox_id, name, coalesce(provider_parent_id, ''), coalesce(role, ''), made_by
		FROM mailboxes ORDER BY connected_account_id, provider_mailbox_id COLLATE "C"`)
	require.NoError(t, err)
	var got transcript
	var m mailsync.Mailbox
	_, err = pgx.ForEachRow(rows, []any{&m.ProviderID, &m.Name, &m.ProviderParentID, &m.Role, &m.MadeBy}, func() error {
		addMailbox(&got, m)
		return nil
	})
	require.NoError(t, err)

	// Then they are those of the sum.
	made := mailboxes()
	slices.SortFunc(made, func(a, b mailsync.Mailbox) int { return strings.Compare(a.ProviderID, b.ProviderID) })
	var want transcript
	for range little.Members {
		for _, m := range made {
			addMailbox(&want, m)
		}
	}
	assert.Equal(t, want.text.String(), got.text.String())
}

// block puts a folder where the content of message 0 of s's first member
// is, so that no file can take that name.
func block(t *testing.T, s stack) {
	t.Helper()
	var id string
	require.NoError(t, s.db.QueryRow(t.Context(), `
		SELECT p.blob_id FROM message_parts p JOIN messages m ON m.id = p.message_id JOIN connected_accounts a ON a.id = m.connected_account_id
		WHERE a.email = $1 AND m.provider_message_id = $2 AND p.blob_id IS NOT NULL ORDER BY p.path LIMIT 1`, address(0), providerID(0)).Scan(&id))
	files := s.contentFiles(t)
	at := slices.IndexFunc(files, func(name string) bool { return strings.HasPrefix(filepath.Base(name), id) })
	require.GreaterOrEqual(t, at, 0, id)
	require.NoError(t, os.Remove(files[at]))
	require.NoError(t, os.MkdirAll(filepath.Join(files[at], "taken"), 0o700))
}

// Content that is not stored, e.g. on a full disk, ends a seeding, and its
// message gets no parts that would name it.
func TestFillContentFails(t *testing.T) {
	t.Parallel()

	// Given a message whose parts are not saved, and whose file can't be.
	s := seededStack(t)
	block(t, s)
	const parts = `FROM message_parts WHERE message_id = (
		SELECT m.id FROM messages m JOIN connected_accounts a ON a.id = m.connected_account_id
		WHERE a.email = $1 AND m.provider_message_id = $2)`
	_, err := s.db.Exec(t.Context(), "DELETE "+parts, address(0), providerID(0))
	require.NoError(t, err)

	// When the seeding goes on.
	err = s.seeder(t, microtime.Now).Fill(t.Context(), little, ArchiveWords)

	// Then it ends with the store's error.
	require.ErrorContains(t, err, "rename")
	var saved int
	require.NoError(t, s.db.QueryRow(t.Context(), "SELECT count(*) "+parts, address(0), providerID(0)).Scan(&saved))
	assert.Zero(t, saved)
}

// A text that is not replaced ends a change, which stays unfinished.
func TestChangeContentFails(t *testing.T) {
	t.Parallel()
	s := seededStack(t)
	block(t, s)
	seeder := s.seeder(t, microtime.Now)

	err := seeder.Change(t.Context())

	require.ErrorContains(t, err, "rename")
	at, err := s.position(t.Context())
	require.NoError(t, err)
	assert.Equal(t, position{saved: little.Messages}.String(), at, "messages are saved as changed")
	require.ErrorIs(t, seeder.Fill(t.Context(), little, ArchiveWords), errMidChange)
}

// A finished seeding asked for again changes nothing, whoever joined since
// and whichever account of their own a seeded member connected, also when it
// is stopped on the way. It prints the password again.
func TestFillTwice(t *testing.T) {
	t.Parallel()
	s := seededStack(t)
	s.addMember(t, "administrator@example.com")
	seeder := s.seeder(t, microtime.Now)
	first, err := seeder.identities.ReadCredentials(t.Context(), address(0))
	require.NoError(t, err)
	_, err = seeder.mail.InsertConnectedAccount(t.Context(), connectedaccount.NewAccount{
		UserID: first.User.ID, Provider: provider.Gmail, Email: "own@example.com", Subject: "own", CreatedAt: microtime.Now(),
	}, func(int64) encryption.Sealed { return encryption.SealedFrom("1", []byte("own token")) })
	require.NoError(t, err)
	before := s.state(t)

	// Stopped before it begins, then after each answer of the database.
	var printed strings.Builder
	seeder.settings.Progress = &printed
	stops := 0
	for {
		printed.Reset()
		ctx, stop := context.WithCancel(t.Context())
		if stops == 0 {
			stop()
		}
		count := nth(stops, stop)
		s.answered.call.Store(&count)
		err := seeder.Fill(ctx, little, ArchiveWords)
		stop()
		s.answered.call.Store(nil)
		if err == nil {
			break
		}
		require.ErrorIs(t, err, context.Canceled)
		stops++
	}

	assert.Greater(t, stops, 10, "too few stops to reach each step")
	assert.Equal(t, before, s.state(t))
	assert.Equal(t, filled(t, seeder), printed.String())
}

// written is what a run on [little] prints of the mail.
var written = fmt.Sprintf("Reading the texts.\n%s: %d messages.\n%s: %d messages.\n", address(0), little.Messages, address(1), little.Messages)

// filled returns what a [Seeder.Fill] of [little] by seeder prints to its
// end: whoever fills a stack then has the password that opens it.
func filled(t *testing.T, seeder *Seeder) string {
	t.Helper()
	password, err := seeder.files.password()
	require.NoError(t, err)
	return written + "Each member's password: " + password.Reveal() + "\n"
}

// make services-wipe deletes a development stack's database and leaves its
// content folder, so a new database beside the old mail's files is seeded
// from the start, over them.
func TestFillAfterWipe(t *testing.T) {
	t.Parallel()

	// Given the content folder of mail whose change was stopped, at its fifth
	// reading of the clock: some of its texts are changed.
	old := seededStack(t)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	seeder := old.seeder(t, counted(nth(5, stop)))
	require.ErrorIs(t, seeder.Change(ctx), context.Canceled)
	oldPassword, err := seeder.files.password()
	require.NoError(t, err)

	// When the same mail is asked for on a new database.
	wiped := newStackOn(t, old.folder)
	seeder = wiped.seeder(t, microtime.Now)
	var printed strings.Builder
	seeder.settings.Progress = &printed
	require.NoError(t, seeder.Fill(t.Context(), little, ArchiveWords))

	// Then it is whole and not changed, under a password that signs its
	// members in and that the tool printed.
	fresh := seededStack(t)
	assert.Equal(t, fresh.mail(t), wiped.mail(t))
	assert.Len(t, wiped.contentFiles(t), len(fresh.contentFiles(t)))
	facts, err := seeder.files.readFacts()
	require.NoError(t, err)
	assert.Zero(t, facts.Changes)
	password, err := seeder.files.password()
	require.NoError(t, err)
	assert.NotEqual(t, oldPassword.Reveal(), password.Reveal())
	assert.Equal(t, filled(t, seeder), printed.String())
	for member := range little.Members {
		saved, err := seeder.identities.ReadCredentials(t.Context(), address(member))
		require.NoError(t, err)
		same, err := saved.PasswordHash.Verify(t.Context(), seeder.hashes, password)
		require.NoError(t, err)
		assert.True(t, same, address(member))
	}
}

// A database from before the last change beside the facts and files from
// after it, e.g. a backup restored in place, is brought to what the facts
// say, or straight to the change after that.
func TestAfterRestore(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		run     func(ctx context.Context, s *Seeder) error
		changes int // of the mail it ends with
	}{
		"fill makes the change the facts count": {
			run: func(ctx context.Context, s *Seeder) error { return s.Fill(ctx, little, ArchiveWords) }, changes: 1,
		},
		"change-mail makes the one after it": {
			run: func(ctx context.Context, s *Seeder) error { return s.Change(ctx) }, changes: 2,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Given the content folder of changed mail with the database from
			// before, its accounts and members the same.
			changed := seededStack(t)
			require.NoError(t, changed.seeder(t, microtime.Now).Change(t.Context()))
			restored := seededStack(t)
			restored.folder = changed.folder

			// When the tool runs.
			require.NoError(t, c.run(t.Context(), restored.seeder(t, microtime.Now)))

			// Then the mail is as after so many changes, one after the other.
			want := seededStack(t)
			for range c.changes {
				require.NoError(t, want.seeder(t, microtime.Now).Change(t.Context()))
			}
			assert.Equal(t, want.mail(t), restored.mail(t))
		})
	}
}

// transcript keeps what is added to a sum, so that a failed comparison shows
// the fields that differ.
type transcript struct {
	hash.Hash // nil: only Write is called
	text      strings.Builder
}

func (t *transcript) Write(p []byte) (int, error) { return t.text.Write(p) }

// requireStored fails unless saved holds what the sum of the mail of boxes
// in round is of: every field of each message and part, and every byte of
// content.
func requireStored(t *testing.T, boxes []*mailbox, round int, saved map[string]savedMessage) {
	t.Helper()
	for _, box := range boxes {
		in := *box
		in.round = round
		for n := range in.plan {
			where := fmt.Sprintf("%s, message %d, after %d changes", address(in.member), n, round)
			message, stored := in.message(n), saved[address(in.member)+" "+providerID(n)]
			root, contents, err := in.parts(n)
			require.NoError(t, err)

			// The database keeps no order of a message's mailboxes.
			slices.Sort(message.MailboxProviderIDs)
			var want, got transcript
			addMessage(&want, message)
			addPart(&want, root, "")
			addMessage(&got, stored.Row)
			for _, part := range stored.Parts {
				addPart(&got, part.Row, part.Path)
			}
			require.Equal(t, want.text.String(), got.text.String(), where)

			var wantContent, gotContent []string
			for _, c := range contents {
				raw, err := io.ReadAll(c.bytes)
				require.NoError(t, err)
				wantContent = append(wantContent, string(raw))
			}
			for _, part := range stored.Parts {
				if part.Row.Kind != messagecontent.KindMultipart {
					gotContent = append(gotContent, part.Content)
				}
			}
			// Not Equal, which would print whole files.
			require.True(t, slices.Equal(wantContent, gotContent), where)
		}
	}
}

// A change gives every message another subject and other words, so a rebuild
// of the search index finds none it can skip, and keeps all the rest: its
// ID, the size of each part, and the name of each file. The second turns
// the words back. Each gives a message a higher version, as a provider does
// with each change. Neither prints a password. The facts say when the last
// one ended, in UTC: the age of the content folder's files counts from it
// (measure/run.sh).
func TestChange(t *testing.T) {
	t.Parallel()

	// Given seeded mail whose password is gone, which a change does not need.
	clock := abroad()
	const eachVersion = "SELECT DISTINCT provider_version::text FROM messages"
	s := seededStack(t)
	seeder := s.seeder(t, func() time.Time { return clock })
	var printed strings.Builder
	seeder.settings.Progress = &printed
	first, ids := s.mail(t), s.ids(t)
	versions := s.column(t, eachVersion)
	files := s.contentFiles(t)
	require.NoError(t, os.Remove(filepath.Join(s.folder, passwordFile)))

	// When every message is changed, and again.
	require.NoError(t, seeder.Change(t.Context()))
	second := s.mail(t)
	versions = append(versions, s.column(t, eachVersion)...)
	changedOnce := clock
	clock = clock.Add(time.Hour)
	require.NoError(t, seeder.Change(t.Context()))
	third := s.mail(t)
	versions = append(versions, s.column(t, eachVersion)...)
	assert.Equal(t, written+written, printed.String())

	// Then what is stored is what the mail's sum is of, each time.
	boxes, _, err := seeder.plan(little, reading(littleTexts))
	require.NoError(t, err)
	for round, saved := range []map[string]savedMessage{first, second, third} {
		requireStored(t, boxes, round, saved)
	}

	// And nothing but the words differs, and they do in every message.
	assert.Equal(t, ids, s.ids(t))
	assert.Equal(t, files, s.contentFiles(t))
	assert.Equal(t, []string{"1", "2", "3"}, versions, "the versions of all messages after each")
	rest := func(m mailsync.Message) mailsync.Message {
		m.Subject, m.Preview, m.Version = "", "", 0
		return m
	}
	for name, was := range first {
		changed, back := second[name], third[name]
		assert.Equal(t, was.Row.Subject+" changed1", changed.Row.Subject, name)
		assert.Equal(t, was.Row.Subject+" changed2", back.Row.Subject, name)
		for _, now := range []savedMessage{changed, back} {
			assert.Equal(t, rest(was.Row), rest(now.Row), name)
			require.Len(t, now.Parts, len(was.Parts), name)
		}
		for i, part := range was.Parts {
			assert.Equal(t, part.Row, changed.Parts[i].Row, name)
			assert.Equal(t, part, back.Parts[i], name)
			if part.Content == "" {
				continue
			}
			// Every line of the made-up texts has two different words. A file
			// is no text, and stays.
			isText := part.Row.Kind == messagecontent.KindText
			assert.Equal(t, isText, part.Content != changed.Parts[i].Content, "%s: %s", name, part.Path)
		}
	}

	// And the facts count both, with the time the later one ended.
	facts, err := seeder.files.readFacts()
	require.NoError(t, err)
	assert.Equal(t, 2, facts.Changes)
	assert.False(t, facts.Changing)
	require.NotNil(t, facts.ChangedAt)
	assert.Equal(t, clock.UTC(), *facts.ChangedAt)
	assert.True(t, facts.ChangedAt.After(changedOnce), "the first change ended at %s, the second at %s", changedOnce, facts.ChangedAt)
}

// Made-up words are the same on each read, so a stopped seeding of them goes
// on. Its facts name no archive.
func TestFillMadeUpWords(t *testing.T) {
	t.Parallel()

	// Given a seeding of made-up words, stopped after its first messages.
	s := newStack(t)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	require.ErrorIs(t, s.seeder(t, counted(nth(15, stop))).Fill(ctx, little, MadeUpWords), context.Canceled)

	// When it is asked for again.
	seeder := s.seeder(t, microtime.Now)
	err := seeder.Fill(t.Context(), little, MadeUpWords)

	// Then the stack holds the mail of those words, whole.
	require.NoError(t, err)
	boxes, _, err := seeder.plan(little, madeUpWords())
	require.NoError(t, err)
	requireStored(t, boxes, 0, s.mail(t))
	facts, err := seeder.files.readFacts()
	require.NoError(t, err)
	assert.Empty(t, facts.ArchiveSHA256)
}

// A change takes the words the mail is made of: made-up ones, though the
// settings name an archive.
func TestChangeMadeUpWords(t *testing.T) {
	t.Parallel()

	// Given a seeding of made-up words.
	s := newStack(t)
	seeder := s.seeder(t, microtime.Now)
	require.NoError(t, seeder.Fill(t.Context(), little, MadeUpWords))

	// When its mail is changed.
	err := seeder.Change(t.Context())

	// Then it is still of those words, all of it changed.
	require.NoError(t, err)
	boxes, _, err := seeder.plan(little, madeUpWords())
	require.NoError(t, err)
	requireStored(t, boxes, 1, s.mail(t))
}

// changedOtherwise returns what leaves the facts of a stack as a tool does
// that makes the same mail and changes it in another way: by not changing
// it, so that its sum stays. changes and changing are the facts'.
func changedOtherwise(changes int, changing bool) func(t *testing.T, s stack) {
	return func(t *testing.T, s stack) {
		t.Helper()
		files := s.seeder(t, microtime.Now).files
		facts, err := files.readFacts()
		require.NoError(t, err)
		facts.Changes, facts.Changing = changes, changing
		require.NoError(t, files.saveFacts(*facts))
	}
}

// Only whole mail of the tool's own can be changed, or a change of it that
// was stopped. Where the stack alone tells, it is refused before the archive
// is read.
func TestChangeRefused(t *testing.T) {
	t.Parallel()
	nothing := func(*testing.T, stack) {}
	for name, c := range map[string]struct {
		on    func(*testing.T) stack
		given func(t *testing.T, s stack)
		from  Source
		want  error
	}{
		"a new stack":       {on: newStack, given: nothing, from: notRead, want: errNotSeeded},
		"a stopped seeding": {on: newStack, given: fillUntil(15), from: notRead, want: errNotSeeded},
		"a seeding stopped before its first account": {
			on: newStack, given: fillUntil(5), from: notRead, want: errNotSeeded,
		},
		"members no seeding made": {
			on: newStack, given: func(t *testing.T, s stack) { s.addMember(t, "someone@example.com") },
			from: notRead, want: errHasMembers,
		},
		// The database of an earlier seeding of the same numbers, e.g. a backup
		// restored since: only the password tells.
		"the files of another seeding": {
			on: seededStack, given: func(t *testing.T, s stack) {
				require.NoError(t, os.WriteFile(filepath.Join(s.folder, passwordFile), []byte("of a later seeding"), 0o600))
			},
			from: notRead, want: errOtherMail,
		},
		"a password that can't be read": {
			on: seededStack, given: func(t *testing.T, s stack) {
				password := filepath.Join(s.folder, passwordFile)
				require.NoError(t, os.Remove(password))
				require.NoError(t, os.Mkdir(password, 0o700))
			},
			from: notRead, want: syscall.EISDIR,
		},
		"an archive that is not the one": {on: seededStack, given: nothing, from: notRead, want: errNotRead},
		"other mail":                     {on: seededStack, given: nothing, from: reading(otherTexts), want: errOtherMail},
		"mail this tool changes in another way": {
			on: seededStack, given: changedOtherwise(1, false), from: reading(littleTexts), want: errOtherMail,
		},
		"a stopped change this tool makes in another way": {
			on: seededStack, given: changedOtherwise(0, true), from: reading(littleTexts), want: errOtherMail,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := c.on(t)
			c.given(t, s)
			seeder := s.seeder(t, microtime.Now)
			seeder.settings.Archive = c.from
			before := s.state(t)

			err := seeder.Change(t.Context())

			require.ErrorIs(t, err, c.want)
			assert.Equal(t, before, s.state(t))
		})
	}
}

// Reading the archive, planning, and summing take minutes. A change stopped
// meanwhile, or as it looks at the stack, leaves whole mail, which still
// counts as whole.
func TestChangeStoppedEarly(t *testing.T) {
	t.Parallel()
	for name, answers := range map[string]int{
		"after its first answer of the database": 1,
		"after its second":                       2,
		"while it reads the archive":             0,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := seededStack(t)
			seeder := s.seeder(t, microtime.Now)
			before := s.state(t)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			count := nth(answers, stop)
			s.answered.call.Store(&count)
			seeder.settings.Archive.Read = func() ([]Text, error) {
				assert.Zero(t, answers, "it goes on to the archive")
				stop()
				return littleTexts, nil
			}

			err := seeder.Change(ctx)

			s.answered.call.Store(nil)
			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, before, s.state(t))
		})
	}
}

// A stopped change leaves messages of both kinds, which no row tells while
// the first batch changes. Until the change is asked for again and finishes,
// the facts say so and a seeding refuses.
func TestChangeStopped(t *testing.T) {
	t.Parallel()
	whole := seededStack(t)
	require.NoError(t, whole.seeder(t, microtime.Now).Change(t.Context()))
	want := whole.mail(t)

	for name, at := range map[string]string{
		"in the first batch": position{saved: little.Messages}.String(),
		"after it":           position{round: 1, saved: testBatch}.String(),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Given a change stopped at its fifth reading of the clock from when
			// the first member's position is at.
			s := seededStack(t)
			before := s.mail(t)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			var readings atomic.Int64
			clock := func() time.Time {
				if position, err := s.position(t.Context()); assert.NoError(t, err) && position == at && readings.Add(1) == 5 {
					stop()
				}
				return microtime.Now()
			}
			stopped := s.seeder(t, clock)
			stopped.settings.Commit = "another"
			require.ErrorIs(t, stopped.Change(ctx), context.Canceled)
			position, err := s.position(t.Context())
			require.NoError(t, err)
			require.Equal(t, at, position)
			require.NotEqual(t, before, s.mail(t), "no message changed yet")

			// When a seeding is asked for, and then the change again.
			seeder := s.seeder(t, microtime.Now)
			refused := seeder.Fill(t.Context(), little, ArchiveWords)
			halfway, factsErr := seeder.files.readFacts()
			err = seeder.Change(t.Context())

			// Then the seeding is refused, and the change ends as one that never
			// stopped. The facts name the tool of the last run, which makes the
			// mail their sum is of.
			require.ErrorIs(t, refused, errMidChange)
			require.NoError(t, factsErr)
			assert.True(t, halfway.Changing)
			assert.Equal(t, "another", halfway.Commit)
			require.NoError(t, err)
			assert.Equal(t, want, s.mail(t))
			facts, err := seeder.files.readFacts()
			require.NoError(t, err)
			assert.Equal(t, 1, facts.Changes)
			assert.False(t, facts.Changing)
			assert.Equal(t, "test", facts.Commit)
			require.NoError(t, seeder.Fill(t.Context(), little, ArchiveWords))
		})
	}
}

// What measures the mail reads these names from the facts, e.g.
// measure/record-head.sh, and what the facts say must be the stack's. Their
// times are in UTC, whichever zone the machine that seeds is in.
func TestFacts(t *testing.T) {
	t.Parallel()
	s := seededStack(t)

	raw, err := os.ReadFile(filepath.Join(s.folder, factsFile))
	require.NoError(t, err)
	var facts map[string]any
	require.NoError(t, json.Unmarshal(raw, &facts))
	for _, name := range []string{"startedAt", "finishedAt"} {
		at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(facts[name]))
		require.NoError(t, err, name)
		assert.WithinRange(t, at, microtime.Now().Add(-time.Hour), microtime.Now(), name)
		assert.Equal(t, time.UTC, at.Location(), name)
		delete(facts, name)
	}
	boxes, _, err := s.seeder(t, microtime.Now).plan(little, reading(littleTexts))
	require.NoError(t, err)
	sum, err := sumMail(t.Context(), boxes, 0)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"members": float64(little.Members), "messagesPerMember": float64(little.Messages), "bytesPerMember": float64(little.Bytes),
		"addresses": []any{"member1@amplop.example", "member2@amplop.example"},
		"files":     float64(len(s.contentFiles(t))), "archiveSha256": testArchive, "mailSha256": sum, "commit": "test",
		"changes": float64(0), "changedAt": nil, "changing": false,
		"firstDay": firstDay.Format(time.RFC3339), "lastDay": lastDay.Format(time.RFC3339),
	}, facts)
}

// A disk that takes a file of the tool's no more ends the run with its error,
// wherever it happens, and the run goes on once asked again.
func TestDiskFails(t *testing.T) {
	t.Parallel()
	broken := errors.New("input/output error")
	for name, c := range map[string]struct {
		on    func(*testing.T) stack
		run   func(ctx context.Context, s *Seeder) error
		ended bool  // whether seeded mail is already as the run leaves it
		fails []int // the sync that fails, of each run in turn: a save has two
	}{
		// The first five of a run that saves the facts, the password, and the
		// finished facts, then the last of one that saves only those.
		"seeding": {on: newStack, ended: true, fails: []int{1, 2, 3, 4, 5, 2}, run: func(ctx context.Context, s *Seeder) error { return s.Fill(ctx, little, ArchiveWords) }},
		// The facts of a change that started, then of one that finished.
		"change": {on: seededStack, fails: []int{1, 2, 3}, run: func(ctx context.Context, s *Seeder) error { return s.Change(ctx) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			want := seededStack(t)
			if !c.ended {
				require.NoError(t, c.run(t.Context(), want.seeder(t, microtime.Now)))
			}
			s := c.on(t)
			seeder := s.seeder(t, microtime.Now)

			for _, fails := range c.fails {
				syncs := 0
				seeder.files.sync = func(file *os.File) error {
					if syncs++; syncs == fails {
						return broken
					}
					return file.Sync()
				}
				require.ErrorIs(t, c.run(t.Context(), seeder), broken, "sync %d", fails)
			}
			seeder.files.sync = (*os.File).Sync
			require.NoError(t, c.run(t.Context(), seeder))
			assert.Equal(t, want.mail(t), s.mail(t))
		})
	}
}

// Rows the tool did not write in its own member's account, e.g. of a real
// sync, stop it with a reason rather than get made-up mail among them.
func TestFillForeignRows(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ change, want string }{
		"a provider's sync position": {"UPDATE sync_states SET position = '4096'", "read how far the seeding came"},
		"a message of another ID with no content": {
			"WITH one AS (UPDATE messages SET provider_message_id = 'other' WHERE id = (SELECT id FROM messages LIMIT 1) RETURNING id) " +
				"DELETE FROM message_parts WHERE message_id IN (SELECT id FROM one)", "read a seeded message's number",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := seededStack(t)
			_, err := s.db.Exec(t.Context(), c.change)
			require.NoError(t, err)

			err = s.seeder(t, microtime.Now).Fill(t.Context(), little, ArchiveWords)

			require.ErrorContains(t, err, c.want)
		})
	}
}

// A message amplop would refuse from a provider ends the seeding: its row
// stays without parts, so it is not taken for one that is whole.
func TestFillRefusedMessage(t *testing.T) {
	t.Parallel()

	// Given a message whose content is not stored yet, and a plan that gives
	// it more parts than amplop reads.
	s := seededStack(t)
	seeder := s.seeder(t, microtime.Now)
	boxes, _, err := seeder.plan(little, reading(littleTexts))
	require.NoError(t, err)
	boxes[0].plan[0].attachments = make([]attachment, messagecontent.MaxParts)
	const saved = `FROM message_parts WHERE message_id = (
		SELECT m.id FROM messages m JOIN connected_accounts a ON a.id = m.connected_account_id
		WHERE a.email = $1 AND m.provider_message_id = $2)`
	deleted, err := s.db.Exec(t.Context(), "DELETE "+saved, address(0), providerID(0))
	require.NoError(t, err)
	require.Positive(t, deleted.RowsAffected())

	// When the seeding goes on.
	err = seeder.write(t.Context(), boxes, 0)

	// Then it ends there.
	require.ErrorIs(t, err, messagecontent.ErrTooManyParts)
	var parts int
	require.NoError(t, s.db.QueryRow(t.Context(), "SELECT count(*) "+saved, address(0), providerID(0)).Scan(&parts))
	assert.Zero(t, parts)
}

// A content folder amplop can't keep mail in ends each command before it
// writes anything.
func TestWithoutContentFolder(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		on  func(*testing.T) stack
		run func(context.Context, *Seeder) error
	}{
		"a seeding": {newStack, func(ctx context.Context, s *Seeder) error { return s.Fill(ctx, little, ArchiveWords) }},
		"a change":  {seededStack, func(ctx context.Context, s *Seeder) error { return s.Change(ctx) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Given a file where amplop's own folder should be.
			s := c.on(t)
			own := filepath.Join(s.folder, "amplop-content")
			require.NoError(t, os.RemoveAll(own))
			require.NoError(t, os.WriteFile(own, nil, 0o600))
			before := s.state(t)

			// When
			err := c.run(t.Context(), s.seeder(t, microtime.Now))

			// Then
			require.ErrorContains(t, err, "amplop-content is no folder")
			assert.Equal(t, before, s.state(t))
		})
	}
}

// The key ID saved with a seeded account's placeholder token is one that
// AMPLOP_LOST_KEY_IDS takes, as every ID a database holds.
func TestNoTokenKeyID(t *testing.T) {
	// When
	ids, err := encryption.ParseKeyIDs(noToken.KeyID())

	// Then
	require.NoError(t, err)
	assert.Equal(t, []string{noToken.KeyID()}, ids)
}
