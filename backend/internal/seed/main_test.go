package seed

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/messagecontent/folder"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Options{
		Up: func(ctx context.Context, dbURL string, logger *slog.Logger) error {
			return postgres.Migrate(ctx, databaseSettings(dbURL), nil, logger)
		},
		// The tests run side by side, each with a pool or two of its own.
		MaxConnections: 500,
	})
	if seeded.folder != "" {
		os.RemoveAll(seeded.folder) //nolint:errcheck // In the system's folder for temporary files.
	}
}

// databaseSettings returns the kit's database at dbURL as amplop's
// settings, its password apart from the address.
func databaseSettings(dbURL string) postgres.Settings {
	return postgres.Settings{URL: postgrestest.Address(dbURL), Password: sensitive.NewText(postgrestest.Password())}
}

// little is a seeding of a few batches ([testBatch]) for each member.
var little = Numbers{Members: 2, Messages: 30, Bytes: 3_000_000}

// littleTexts are the texts of the tests' mail.
var littleTexts = madeUp(200)

// testBatch is the batch of the tests' seeders.
const testBatch = 10

// seeded is a stack that holds the mail of [little] and [littleTexts], made
// once and copied by [seededStack]: a seeding waits for the disk at each
// file, a copy does not.
var seeded struct {
	once     sync.Once
	folder   string
	database postgrestest.Template
	err      error
}

// seededStack returns a stack of the test's own as [Seeder.Fill] left it.
func seededStack(t *testing.T) stack {
	t.Helper()
	seeded.once.Do(func() {
		// Not the test's own folder, which ends with it.
		seeded.folder, seeded.err = os.MkdirTemp("", "amplop-seed-test")
		if seeded.err != nil {
			return
		}
		seeded.database, seeded.err = postgrestest.NewTemplate(context.Background(), func(dbURL string) error {
			db, err := postgres.Open(context.Background(), databaseSettings(dbURL), "amplop test")
			if err != nil {
				return err
			}
			defer db.Close()
			seeder, err := newSeeder(stack{db: db, folder: seeded.folder}, abroad)
			if err != nil {
				return err
			}
			return seeder.Fill(context.Background(), little, ArchiveWords)
		})
	})
	require.NoError(t, seeded.err)
	folder := filepath.Join(t.TempDir(), "content")
	require.NoError(t, os.CopyFS(folder, os.DirFS(seeded.folder)))
	return openStack(t, seeded.database.Copy(t), folder)
}

// abroad returns the machine's time in a zone that is not UTC, as most
// machines' is.
func abroad() time.Time { return microtime.Now().In(time.FixedZone("abroad", 7*60*60)) }

// madeUp returns n texts to read as the archive's, none of them the same,
// most of several lines, some with a blank one between them. They hold what
// HTML has to escape, as real mail does.
func madeUp(n int) []Text {
	texts := make([]Text, n)
	for i := range texts {
		line := fmt.Sprintf("letter %d says  <hello> to \"yöu\" & 'all'\n", i)
		if i%3 == 0 {
			line += "\n"
		}
		texts[i] = Text{Subject: fmt.Sprintf("Subject <%d>", i), Body: strings.TrimSpace(strings.Repeat(line, 1+i%30))}
	}
	return texts
}

// testArchive stands for the SHA-256 of the archive the tests' texts are of.
const testArchive = "of the tests' texts"

// reading returns an archive of texts.
func reading(texts []Text) Source {
	return Source{SHA256: testArchive, Read: func() ([]Text, error) { return texts, nil }}
}

// stack is what a seeding writes to: a database and a content folder of the
// test's own.
type stack struct {
	db     *pgxpool.Pool
	folder string
	// answered is called after each query of db is answered.
	answered *answerHook
}

// answerHook calls a function the test sets after each query that a pool is
// answered (https://pkg.go.dev/github.com/jackc/pgx/v5#QueryTracer).
type answerHook struct{ call atomic.Pointer[func()] }

func (*answerHook) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (h *answerHook) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {
	if call := h.call.Load(); call != nil {
		(*call)()
	}
}

func newStack(t *testing.T) stack {
	t.Helper()
	return newStackOn(t, t.TempDir())
}

// newStackOn returns a new database beside the content folder at folder.
func newStackOn(t *testing.T, folder string) stack {
	t.Helper()
	return openStack(t, postgrestest.Migrated(t), folder)
}

// openStack returns the stack of the kit's database at dbURL, whose pool
// closes when the test ends, and of the content folder at folder.
func openStack(t *testing.T, dbURL, folder string) stack {
	t.Helper()
	opened, err := postgres.Open(t.Context(), databaseSettings(dbURL), "amplop test")
	require.NoError(t, err)
	settings := opened.Config()
	opened.Close()
	s := stack{folder: folder, answered: &answerHook{}}
	settings.ConnConfig.Tracer = s.answered
	s.db, err = pgxpool.NewWithConfig(t.Context(), settings)
	require.NoError(t, err)
	t.Cleanup(s.db.Close)
	return s
}

// seeder returns a [Seeder] of s that saves [testBatch] messages at a time,
// reads now as its clock, and has an archive of [littleTexts].
func (s stack) seeder(t *testing.T, now func() time.Time) *Seeder {
	t.Helper()
	seeder, err := newSeeder(s, now)
	require.NoError(t, err)
	return seeder
}

// newSeeder is [stack.seeder] outside a test.
func newSeeder(s stack, now func() time.Time) (*Seeder, error) {
	seeder, err := New(s.db, Settings{ContentFolder: s.folder, Archive: reading(littleTexts), Commit: "test", Now: now, Progress: io.Discard})
	if err == nil {
		seeder.batch = testBatch
	}
	return seeder, err
}

// savedMessage is a message as the database and the content folder hold it.
type savedMessage struct {
	Row   mailsync.Message // without the ID amplop gave it, and its account's
	Parts []savedPart      // depth first
}

type savedPart struct {
	Path    string              // where it stands in the tree, as [addPart] writes it
	Row     messagecontent.Part // without the parts under it
	Content string              // what is stored under its ID; empty for a multipart
}

// mail returns the messages s holds, by their member and the provider's
// message ID.
func (s stack) mail(t *testing.T) map[string]savedMessage {
	t.Helper()
	store, err := folder.Open(t.Context(), s.folder, microtime.Now, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	// In the order of the fields of mailsync.Message, which are all here.
	rows, err := s.db.Query(t.Context(), `
		SELECT a.email, m.id, m.connected_account_id, m.provider_message_id, m.provider_thread_id, m.internal_date, m.subject,
			m.from_addresses, m.reply_to_addresses, m.to_addresses, m.cc_addresses, m.preview, m.seen, m.flagged,
			array(SELECT mb.provider_mailbox_id FROM message_mailboxes mm JOIN mailboxes mb ON mb.id = mm.mailbox_id
				WHERE mm.message_id = m.id ORDER BY mb.provider_mailbox_id COLLATE "C"),
			m.provider_version, m.internet_message_id, m.in_reply_to, m.internet_references
		FROM messages m JOIN connected_accounts a ON a.id = m.connected_account_id`)
	require.NoError(t, err)
	type message struct {
		Email string
		mailsync.Message
	}
	messages, err := pgx.CollectRows(rows, pgx.RowToStructByPos[message])
	require.NoError(t, err)

	saved := map[string]savedMessage{}
	for _, m := range messages {
		rows, err := s.db.Query(t.Context(), `
			SELECT concat('.' || nullif(array_to_string(path, '.'), '')), provider_part_id, media_type, charset, filename, size,
				disposition, mime_content_id, kind, related_start, coalesce(blob_id, '00000000-0000-0000-0000-000000000000')
			FROM message_parts WHERE message_id = $1 ORDER BY path`, m.ID)
		require.NoError(t, err)
		parts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (savedPart, error) {
			var part savedPart
			err := row.Scan(&part.Path, &part.Row.ID, &part.Row.MediaType, &part.Row.Charset, &part.Row.Filename, &part.Row.Size,
				&part.Row.Disposition, &part.Row.ContentID, &part.Row.Kind, &part.Row.Start, &part.Row.BlobID)
			return part, err
		})
		require.NoError(t, err)
		for i, part := range parts {
			if part.Row.BlobID != uuid.Nil() {
				parts[i].Content = read(t, store, messagecontent.Ref{Account: m.AccountID, ID: part.Row.BlobID})
			}
		}
		one := savedMessage{Row: m.Message, Parts: parts}
		one.Row.ID, one.Row.AccountID = uuid.Nil(), 0
		saved[m.Email+" "+m.ProviderID] = one
	}
	return saved
}

// read returns the content store holds under ref.
func read(t *testing.T, store messagecontent.Store, ref messagecontent.Ref) string {
	t.Helper()
	stream, err := store.Get(t.Context(), ref)
	require.NoError(t, err)
	defer stream.Close()
	content, err := io.ReadAll(stream)
	require.NoError(t, err)
	return string(content)
}

// contentFiles returns the names of the files amplop's own folder in s
// holds.
func (s stack) contentFiles(t *testing.T) []string {
	t.Helper()
	var names []string
	require.NoError(t, filepath.WalkDir(filepath.Join(s.folder, "amplop-content"), func(name string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			names = append(names, name)
		}
		return err
	}))
	return names
}

// ids returns the ID amplop gave each message of s, by its member and the
// provider's message ID.
func (s stack) ids(t *testing.T) map[string]uuid.UUID {
	t.Helper()
	rows, err := s.db.Query(t.Context(), `
		SELECT a.email || ' ' || m.provider_message_id, m.id
		FROM messages m JOIN connected_accounts a ON a.id = m.connected_account_id`)
	require.NoError(t, err)
	ids := map[string]uuid.UUID{}
	var name string
	var id uuid.UUID
	_, err = pgx.ForEachRow(rows, []any{&name, &id}, func() error {
		ids[name] = id
		return nil
	})
	require.NoError(t, err)
	return ids
}

// state returns a line for all that a run could change in s: each folder's
// name, each file's name, size, time, and sum, and each member's, account's,
// and sync state's row.
func (s stack) state(t *testing.T) []string {
	t.Helper()
	var state []string
	require.NoError(t, filepath.WalkDir(s.folder, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			state = append(state, name)
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(name)
		state = append(state, fmt.Sprint(name, info.Size(), info.ModTime(), sha256.Sum256(raw)))
		return err
	}))
	rows, err := s.db.Query(t.Context(), `
		SELECT concat_ws('|', u.*::text, a.*::text, s.*::text, (SELECT count(*) FROM messages m WHERE m.connected_account_id = a.id))
		FROM users u LEFT JOIN connected_accounts a ON a.user_id = u.id LEFT JOIN sync_states s ON s.connected_account_id = a.id
		ORDER BY u.id, a.id`)
	require.NoError(t, err)
	saved, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return append(state, saved...)
}

// column returns the rows of query, which selects one text.
func (s stack) column(t *testing.T, query string) []string {
	t.Helper()
	rows, err := s.db.Query(t.Context(), query)
	require.NoError(t, err)
	column, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return column
}

// position returns where the sync position of s's first account stands.
func (s stack) position(ctx context.Context) (string, error) {
	var at string
	err := s.db.QueryRow(ctx, "SELECT position FROM sync_states ORDER BY connected_account_id LIMIT 1").Scan(&at)
	return at, err
}

// reader returns a pool of the test's own on s's database, which answers
// without s's hook, and closes when the test ends.
func (s stack) reader(t *testing.T) *pgxpool.Pool {
	t.Helper()
	settings := s.db.Config()
	settings.ConnConfig.Tracer = nil
	reader, err := pgxpool.NewWithConfig(t.Context(), settings)
	require.NoError(t, err)
	t.Cleanup(reader.Close)
	return reader
}

// progress returns how many accounts are made, and where each one's sync
// position stands.
func progress(t *testing.T, db *pgxpool.Pool) string {
	t.Helper()
	var at string
	err := db.QueryRow(t.Context(), `
		SELECT concat_ws(', ', count(*), string_agg(s.position, ', ' ORDER BY a.id))
		FROM connected_accounts a LEFT JOIN sync_states s ON s.connected_account_id = a.id`).Scan(&at)
	assert.NoError(t, err) // Not require: it is called from the seeder's goroutines.
	return at
}
