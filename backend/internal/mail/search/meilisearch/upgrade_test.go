package meilisearch

import (
	"crypto/rand"
	"maps"
	"strings"
	"testing"
	"time"
	"uuid"

	meili "github.com/meilisearch/meilisearch-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcmeilisearch "github.com/testcontainers/testcontainers-go/modules/meilisearch"

	"amplop/internal/mail/search"
	"amplop/internal/testkit/deployimage"
	"amplop/internal/util/sensitive"
)

// oldestImage is a Meilisearch older than any deploy/compose.yaml has run on
// the volume it keeps across versions, so its data comes at least as far as
// an operator's. Move it only as far as needed, in two cases: a newer
// Meilisearch no longer converts its data, and then operators whose volume
// is as old must be told to remove it; or amplop uses a feature it lacks,
// which affects no operator.
const oldestImage = "getmeili/meilisearch:v1.56.0@sha256:1f578fa865f8251894b3bf38d6668d6209a3f451f8f65ab953e129d4c1db5ef4"

// The Meilisearch deploy/compose.yaml runs, with the environment it gets
// there, converts data an older one wrote, and then answers as an index
// written by the new one does. An update of its image is tried on older
// data nowhere else.
func TestUpgrade(t *testing.T) {
	// Given a volume an older Meilisearch wrote messages to, and a fresh
	// index of the same messages.
	environment, err := deployimage.Environment("meilisearch")
	require.NoError(t, err)
	// The older one runs without this setting, as a volume from before
	// deploy/compose.yaml had it was written: the new one must work on it.
	const reduceMemory = "MEILI_EXPERIMENTAL_REDUCE_INDEXING_MEMORY_USAGE"
	require.Contains(t, environment, reduceMemory)
	olderEnvironment := maps.Clone(environment)
	delete(olderEnvironment, reduceMemory)
	image, err := deployimage.Ref("meilisearch")
	require.NoError(t, err)

	key := rand.Text()
	volume := "amplop-test-upgrade-" + strings.ToLower(rand.Text())
	start := func(t *testing.T, image string, environment map[string]string) (*Index, testcontainers.Container) {
		t.Helper()
		container, err := tcmeilisearch.Run(t.Context(), image,
			testcontainers.WithEnv(environment),
			// After the environment, whose key is not filled in.
			tcmeilisearch.WithMasterKey(key),
			testcontainers.WithMounts(testcontainers.VolumeMount(volume, "/meili_data")))
		testcontainers.CleanupContainer(t, container, testcontainers.RemoveVolumes(volume))
		require.NoError(t, err)
		url, err := container.Address(t.Context())
		require.NoError(t, err)
		return New(Settings{URL: url, Key: sensitive.NewText(key), IndexPrefix: "messages_"}), container
	}

	documents, searches := upgradeSamples()
	older, container := start(t, oldestImage, olderEnvironment)
	upsert(t, older, asha, documents...)
	require.NoError(t, testcontainers.TerminateContainer(container))
	fresh := newIndex(t)
	upsert(t, fresh, asha, documents...)

	// When the new Meilisearch starts on that volume and converts it. The
	// test waits for that, as Meilisearch answers searches before it ends,
	// and would never run a write after a conversion that failed:
	// https://www.meilisearch.com/docs/resources/migration/updating
	upgraded, container := start(t, image, environment)
	converted := conversions(t, upgraded)
	require.Len(t, converted, 1)
	require.NoError(t, upgraded.wait(t.Context(), "convert the data", &meili.TaskInfo{TaskUID: converted[0].UID}, nil))

	t.Run("searches answer as on a fresh index", func(t *testing.T) {
		for name, s := range searches {
			// Given
			want := searched(t, fresh, asha, s.query)

			// When
			got := searched(t, upgraded, asha, s.query)

			// Then the samples tell the searches apart, and the converted
			// data answers each in full as the fresh index does.
			assert.ElementsMatch(t, s.found, ids(want), name)
			assert.Equal(t, want, got, name)
		}
	})

	t.Run("new messages are found", func(t *testing.T) {
		// Given
		added := messageIn(ashaWork, "Quarterly report")

		// When
		upsert(t, upgraded, asha, added)

		// Then
		assert.Equal(t, []uuid.UUID{added.ID}, find(t, upgraded, asha, query("quarterly")).IDs)
	})

	// Meilisearch's docs do not say what the option, still set, does then.
	// This runs last, as it stops the container the others use.
	t.Run("a second start converts nothing", func(t *testing.T) {
		// Given
		require.NoError(t, testcontainers.TerminateContainer(container))

		// When
		again, _ := start(t, image, environment)

		// Then
		assert.Len(t, conversions(t, again), 1)
		word := searches["a word"].query
		assert.Equal(t, searched(t, fresh, asha, word), searched(t, again, asha, word))
	})
}

// conversions returns the tasks in which index's Meilisearch converted data
// of an older version, failing the test on an error. Its volume keeps them
// across starts.
func conversions(t *testing.T, index *Index) []meili.Task {
	t.Helper()
	// A type the client has no constant for.
	tasks, err := index.client.GetTasks(t.Context(), &meili.TasksQuery{Types: []meili.TaskType{"upgradeDatabase"}})
	require.NoError(t, err)
	return tasks.Results
}

// upgradeSearch is a search and the messages it finds, in any order.
type upgradeSearch struct {
	query search.Query
	found []uuid.UUID
}

// upgradeSamples returns messages that fill every field of
// [search.Document], and searches by name. Each searchable field of bill
// holds a word no other field has, so a search for it finds bill only
// through that field. Each filter leaves out a message that "a word", the
// same search without it, finds. Each message has a time of its own, which
// orders equal matches.
func upgradeSamples() ([]search.Document, map[string]upgradeSearch) {
	bill := messageIn(ashaWork, "Invoice for October")
	bill.From = "Dewi Lestari <billing@example.net>"
	bill.FromAddresses = []string{"billing@example.net"}
	bill.To = []string{"Gita <gita@example.org>"}
	bill.CC = []string{"Hadi <hadi@example.org>"}
	bill.BodyText = "The courier comes on Monday."
	bill.AltText = "Follow your parcel online."
	bill.HasAttachment = true
	bill.MailboxIDs = []uuid.UUID{inboxBox, clientsBox}
	bill.ConversationMailboxIDs = []uuid.UUID{inboxBox, clientsBox}
	bill.ConversationFlagged = true
	// In bill's conversation, of which a search finds one message.
	reply := messageIn(ashaWork, "Re: Invoice")
	reply.ThreadID = bill.ThreadID
	reply.MailboxIDs = []uuid.UUID{inboxBox}
	reply.ConversationMailboxIDs = bill.ConversationMailboxIDs
	reply.ConversationFlagged = true
	home := messageIn(ashaHome, "Your invoice")
	spam := messageIn(ashaWork, "Invoice overdue")
	spam.MailboxIDs = []uuid.UUID{spamBox}
	japanese := messageIn(ashaWork, "東京都の会議")

	documents := []*search.Document{&bill, &reply, &home, &spam, &japanese}
	samples := make([]search.Document, len(documents))
	for n, d := range documents {
		d.InternalDate = d.InternalDate.Add(time.Duration(n) * time.Hour)
		samples[n] = *d
	}

	filtered := func(filter func(q *search.Query)) search.Query {
		q := query("invoice")
		filter(&q)
		return q
	}
	return samples, map[string]upgradeSearch{
		"a word":         {query("invoice"), []uuid.UUID{bill.ID, home.ID, spam.ID}},
		"a typo":         {query("invioce"), []uuid.UUID{bill.ID, home.ID, spam.ID}},
		"part of a word": {query("東京"), []uuid.UUID{japanese.ID}},
		"no words":       {query(""), []uuid.UUID{japanese.ID, spam.ID, home.ID, reply.ID}},

		"the subject":     {query("october"), []uuid.UUID{bill.ID}},
		"the sender":      {query("lestari"), []uuid.UUID{bill.ID}},
		"a recipient":     {query("gita"), []uuid.UUID{bill.ID}},
		"a CC recipient":  {query("hadi"), []uuid.UUID{bill.ID}},
		"the body":        {query("courier"), []uuid.UUID{bill.ID}},
		"the hidden text": {query("parcel"), []uuid.UUID{bill.ID}},

		"in an account":            {filtered(func(q *search.Query) { q.Accounts = []int64{ashaHome} }), []uuid.UUID{home.ID}},
		"from an address":          {filtered(func(q *search.Query) { q.From = bill.FromAddresses }), []uuid.UUID{bill.ID}},
		"since a time":             {filtered(func(q *search.Query) { q.Since = home.InternalDate }), []uuid.UUID{home.ID, spam.ID}},
		"before a time":            {filtered(func(q *search.Query) { q.Before = home.InternalDate }), []uuid.UUID{bill.ID}},
		"with an attachment":       {filtered(func(q *search.Query) { q.WithAttachment = true }), []uuid.UUID{bill.ID}},
		"outside a mailbox":        {filtered(func(q *search.Query) { q.Scopes = excluding(spamBox) }), []uuid.UUID{bill.ID, home.ID}},
		"a conversation's mailbox": {filtered(func(q *search.Query) { q.Scopes = []search.Scope{{InConversation: []uuid.UUID{clientsBox}}} }), []uuid.UUID{bill.ID}},
		"starred":                  {filtered(func(q *search.Query) { q.Scopes = []search.Scope{{Flagged: true}} }), []uuid.UUID{bill.ID}},
	}
}
