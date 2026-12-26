package meilisearch

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	meili "github.com/meilisearch/meilisearch-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/search"
)

// Documents are stored under the index's field names, IDs as decimal strings,
// the date as Unix milliseconds, and the conversation as the account and the
// thread.
func TestUpsertFields(t *testing.T) {
	index := newIndex(t)
	inbox, label := uuid.New(), uuid.New()
	d := search.Document{
		ID:                 uuid.New(),
		ConnectedAccountID: account,
		ThreadID:           "19a0c3f2e1d4b5a6",
		InternalDate:       time.Date(2026, 11, 7, 9, 0, 0, 250_000_000, time.UTC),
		Subject:            "Invoice",
		From:               "Asha K <asha.k@example.net>",
		To:                 []string{"Budi <budi@example.com>"},
		CC:                 []string{"Citra <citra@example.com>"},
		BodyText:           "Please pay",
		AltText:            "Pay now",
		FromAddresses:      []string{"asha.k@example.net", "Office@Example.net"},
		HasAttachment:      true,
		MailboxIDs:         []uuid.UUID{inbox},

		ConversationMailboxIDs: []uuid.UUID{inbox, label},
		ConversationFlagged:    true,
	}

	require.NoError(t, index.Upsert(t.Context(), owner, documentsOf(d)))
	var stored map[string]any
	require.NoError(t, member(index, owner).GetDocument(t.Context(), d.ID.String(), nil, &stored))

	assert.Equal(t, map[string]any{
		"id":                   d.ID.String(),
		"owner_user_id":        "1",
		"connected_account_id": "11",
		"conversation":         "11/19a0c3f2e1d4b5a6",
		"internal_date":        float64(1794042000250),
		"subject":              "Invoice",
		"from":                 "Asha K <asha.k@example.net>",
		"to":                   []any{"Budi <budi@example.com>"},
		"cc":                   []any{"Citra <citra@example.com>"},
		"body_text":            "Please pay",
		"alt_text":             "Pay now",
		"from_addresses":       []any{"asha.k@example.net", "Office@Example.net"},
		"has_attachment":       true,
		"mailbox_ids":          []any{inbox.String()},

		"conversation_mailbox_ids": []any{inbox.String(), label.String()},
		"conversation_flagged":     true,
	}, stored)
}

// An upsert replaces a stored document whole, so a field the new one lacks
// is gone, rather than merging into it.
func TestUpsertReplaces(t *testing.T) {
	// Given a stored document with a field amplop's documents never have.
	index := newIndex(t)
	d := message("Invoice")
	seed(t, index, owner, map[string]any{"id": d.ID.String(), "owner_user_id": "1", "stale": "left over"})

	// When the message is upserted.
	require.NoError(t, index.Upsert(t.Context(), owner, documentsOf(d)))
	var stored map[string]any
	require.NoError(t, member(index, owner).GetDocument(t.Context(), d.ID.String(), nil, &stored))

	// Then the old field is gone.
	assert.NotContains(t, stored, "stale")
}

// A member's first upsert creates their index with the index's settings.
func TestUpsertCreates(t *testing.T) {
	index := newIndex(t)

	require.NoError(t, index.Upsert(t.Context(), owner, documentsOf(message("Invoice"))))

	assertSettings(t, index, owner)
}

// An upsert applies the settings before it adds the documents, so a
// member's first documents never sit in an index without them, where
// every search, which filters on the owner, would be refused. It writes two
// documents under the limit [New] sets for one request, so they share one.
func TestUpsertSettingsFirst(t *testing.T) {
	index := newIndex(t)
	member := "/indexes/" + index.uid(owner)
	var asked []string
	index.client = proxied(t, func(r *http.Request) {
		if strings.HasPrefix(r.URL.Path, member+"/") && r.Method != http.MethodGet {
			asked = append(asked, r.Method+" "+strings.TrimPrefix(r.URL.Path, member))
		}
	})

	require.NoError(t, index.Upsert(t.Context(), owner, documentsOf(message("Invoice"), message("Receipt"))))

	assert.Equal(t, []string{"PATCH /settings", "POST /documents"}, asked)
}

// Documents past the limit of one request go in several, after the settings,
// which are applied once. Each is sent only once Meilisearch has applied the
// one before.
func TestUpsertBatches(t *testing.T) {
	// Given an index whose batches hold two of three documents.
	index := newIndex(t)
	member := "/indexes/" + index.uid(owner)
	var asked []string
	var uploads [][]byte
	index.client = proxied(t, func(r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/tasks/") {
			asked = append(asked, "wait")
		}
		if !strings.HasPrefix(r.URL.Path, member+"/") || r.Method == http.MethodGet {
			return
		}
		asked = append(asked, r.Method+" "+strings.TrimPrefix(r.URL.Path, member))
		if r.Method == http.MethodPost {
			uploads = append(uploads, bodyOf(r))
		}
	})
	documents := []search.Document{message("Invoice"), message("Receipt"), message("Voucher")}
	index.maxBatchBytes = 1000

	// When they are written.
	require.NoError(t, index.Upsert(t.Context(), owner, documentsOf(documents...)))

	// Then two batches went out, neither past the limit, and hold all three.
	// A wait asks as often as it takes, so its requests count as one.
	assert.Equal(t, []string{"PATCH /settings", "wait", "POST /documents", "wait", "POST /documents", "wait"}, slices.Compact(asked))
	assert.Equal(t, [][]string{{"Invoice", "Receipt"}, {"Voucher"}}, subjectsOf(t, uploads))
	for _, body := range uploads {
		assert.LessOrEqual(t, len(body), index.maxBatchBytes)
	}
	stored, err := index.DocumentIDs(t.Context(), owner)
	require.NoError(t, err)
	assert.Len(t, stored, 3)
}

// A request holds documents up to the limit to the byte, the end of each line
// included.
func TestUpsertBatchLimit(t *testing.T) {
	// Given two documents, and the bytes they take in one request.
	documents := []search.Document{message("Invoice"), message("Receipt")}
	size := 0
	for _, d := range documents {
		line, err := json.Marshal(documentOf(owner, d))
		require.NoError(t, err)
		size += len(line) + len("\n")
	}

	for _, c := range []struct {
		name  string
		limit int
		want  [][]string
	}{
		{"a limit they fill exactly takes both", size, [][]string{{"Invoice", "Receipt"}}},
		{"one byte less splits them", size - 1, [][]string{{"Invoice"}, {"Receipt"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			index := newIndex(t)
			index.maxBatchBytes = c.limit
			var uploads [][]byte
			index.client = proxied(t, func(r *http.Request) {
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/documents") {
					uploads = append(uploads, bodyOf(r))
				}
			})

			// When they are written.
			err := index.Upsert(t.Context(), owner, documentsOf(documents...))

			// Then they went out as the limit allows.
			require.NoError(t, err)
			assert.Equal(t, c.want, subjectsOf(t, uploads))
		})
	}
}

// A document larger than the limit of one request is still written, in a
// request of its own.
func TestUpsertLargeDocument(t *testing.T) {
	// Given large documents, each past the limit alone, that take turns with
	// small ones.
	index := newIndex(t)
	index.maxBatchBytes = 1000
	var uploads [][]byte
	index.client = proxied(t, func(r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/documents") {
			uploads = append(uploads, bodyOf(r))
		}
	})
	large := func(subject string) search.Document {
		d := message(subject)
		d.BodyText = strings.Repeat("a", index.maxBatchBytes)
		return d
	}

	// When they are written.
	err := index.Upsert(t.Context(), owner, documentsOf(large("Report"), message("Invoice"), large("Minutes"), message("Receipt")))

	// Then none shared its request.
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"Report"}, {"Invoice"}, {"Minutes"}, {"Receipt"}}, subjectsOf(t, uploads))
	stored, err := index.DocumentIDs(t.Context(), owner)
	require.NoError(t, err)
	assert.Len(t, stored, 4)
}

// An error while the documents are read ends the upsert with that error, not
// as a success that lacks the rest.
func TestUpsertReadFails(t *testing.T) {
	// Given documents whose second cannot be read.
	index := newIndex(t)
	errRead := errors.New("read failed")
	var wentOn bool
	documents := func(yield func(search.Document, error) bool) {
		if yield(message("Invoice"), nil) && yield(search.Document{}, errRead) {
			wentOn = true
		}
	}

	// When they are written.
	err := index.Upsert(t.Context(), owner, documents)

	// Then the caller gets the error, and nothing after it was asked for.
	require.ErrorIs(t, err, errRead)
	assert.False(t, wentOn)
}

// A Meilisearch that fails partway through the batches fails the upsert as one
// that is unavailable, not as a success that lacks the rest.
func TestUpsertFailsPartway(t *testing.T) {
	for _, c := range []struct {
		name, method, path string
		after              int // such requests answered before the one that fails
	}{
		{"the first batch", http.MethodPost, "/documents", 0},
		{"a later batch", http.MethodPost, "/documents", 1},
		{"the index's creation time after the first batch", http.MethodGet, "", 0},
		{"the comparison before the second", http.MethodGet, "", 1},
		{"the comparison after the last", http.MethodGet, "", 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given documents that each fill a batch, and a Meilisearch that
			// fails one request.
			index := newIndex(t)
			index.maxBatchBytes = 1
			failing := &failingRequest{method: c.method, path: "/indexes/" + index.uid(owner) + c.path, after: c.after, next: transport()}
			index.client = meili.New(address, clientOptions(masterKey, failing)...)

			// When they are written.
			err := index.Upsert(t.Context(), owner, documentsOf(message("Invoice"), message("Receipt"), message("Voucher")))

			// Then the caller hears of it.
			require.ErrorIs(t, err, search.ErrUnavailable)
		})
	}
}

// An index removed between two batches, as by a new, empty Meilisearch, fails
// the upsert: the next batch would create it again without the settings.
func TestUpsertIndexReplaced(t *testing.T) {
	for _, c := range []struct {
		name  string
		after int // batches applied before the index goes
	}{
		{"before the second batch", 1},
		{"before the third", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given documents that each fill a batch, and an index removed
			// while they are read.
			index := newIndex(t)
			index.maxBatchBytes = 1
			var removed error
			documents := func(yield func(search.Document, error) bool) {
				for n := range 4 {
					// The batch before this document is sent once it is added.
					if n == c.after+1 {
						removed = index.DeleteOwner(t.Context(), owner)
					}
					if !yield(message("Invoice"), nil) {
						return
					}
				}
			}

			// When they are written.
			err := index.Upsert(t.Context(), owner, documents)

			// Then the caller hears of it, and no batch made the index again.
			require.NoError(t, removed)
			require.ErrorIs(t, err, errIndexReplaced)
			owners, err := index.Owners(t.Context())
			require.NoError(t, err)
			assert.Empty(t, owners)
		})
	}
}

// An index removed and made again by something else, while the documents after
// the first batch are read, fails the upsert too: it lacks the first batch.
func TestUpsertIndexSwapped(t *testing.T) {
	// Given documents that each fill a batch, and an index swapped while the
	// third is read, before the second is sent.
	index := newIndex(t)
	index.maxBatchBytes = 1
	documents := func(yield func(search.Document, error) bool) {
		if !yield(message("Invoice"), nil) || !yield(message("Receipt"), nil) {
			return
		}
		require.NoError(t, index.DeleteOwner(t.Context(), owner))
		seed(t, index, owner, map[string]any{"id": uuid.New().String(), "owner_user_id": "1"})
		yield(message("Voucher"), nil)
	}

	// When they are written.
	err := index.Upsert(t.Context(), owner, documents)

	// Then the caller hears of it.
	require.ErrorIs(t, err, errIndexReplaced)
}

// An index removed just before a batch is sent, which then makes it again,
// fails the upsert too: the new index has no settings and lacks the batches
// before.
func TestUpsertIndexMadeAgain(t *testing.T) {
	for name, batch := range map[string]int{"by the second of three batches": 2, "by the last": 3} {
		t.Run(name, func(t *testing.T) {
			// Given documents that each fill a batch, and an index removed
			// right before one of them reaches Meilisearch.
			index := newIndex(t)
			index.maxBatchBytes = 1
			direct := newIndex(t)
			direct.prefix = index.prefix
			var sent int
			var removed error
			index.client = proxied(t, func(r *http.Request) {
				if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/documents") {
					return
				}
				sent++
				if sent == batch {
					removed = direct.DeleteOwner(t.Context(), owner)
				}
			})

			// When they are written.
			err := index.Upsert(t.Context(), owner, documentsOf(message("Invoice"), message("Receipt"), message("Voucher")))

			// Then the caller hears of it.
			require.NoError(t, removed)
			require.ErrorIs(t, err, errIndexReplaced)
		})
	}
}
