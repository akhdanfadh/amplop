package meilisearch

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"log"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"testing/iotest"
	"time"
	"uuid"

	meili "github.com/meilisearch/meilisearch-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcmeilisearch "github.com/testcontainers/testcontainers-go/modules/meilisearch"

	"amplop/internal/mail/search"
	"amplop/internal/testkit/deployimage"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// Where the package's Meilisearch answers, and its master key.
var (
	address   string
	masterKey sensitive.Text
)

// TestMain starts one Meilisearch container for the package, in the image
// docker/compose.yaml runs and with the environment it gets there. Docker
// must be running; without it the tests fail rather than skip.
func TestMain(m *testing.M) {
	ctx := context.Background()

	image, imageErr := deployimage.Ref("meilisearch")
	environment, environmentErr := deployimage.Environment("meilisearch")
	if err := errors.Join(imageErr, environmentErr); err != nil {
		log.Fatal(err)
	}
	key := rand.Text()
	masterKey = sensitive.NewText(key)
	container, err := tcmeilisearch.Run(ctx, image,
		testcontainers.WithEnv(environment),
		// After the environment, whose key is not filled in.
		tcmeilisearch.WithMasterKey(key))
	if err != nil {
		log.Fatalf("start Meilisearch (is Docker running?): %v", err)
	}
	defer func() {
		if err := testcontainers.TerminateContainer(container); err != nil {
			log.Printf("stop Meilisearch: %v", err)
		}
	}()

	address, err = container.Address(ctx)
	if err != nil {
		log.Fatalf("Meilisearch address: %v", err)
	}

	m.Run()
}

// newIndex returns a prepared index whose members' indexes are one test's
// own, so tests never see each other's documents.
func newIndex(t *testing.T) *Index {
	t.Helper()

	index := New(Settings{URL: address, Key: masterKey, IndexPrefix: newPrefix()})
	require.NoError(t, index.Prepare(t.Context()))
	return index
}

// newPrefix returns a prefix of index names no other test uses.
func newPrefix() string {
	return "test_" + strings.ToLower(rand.Text()) + "_"
}

// member returns the client for owner's Meilisearch index, to read or
// write it around [Index].
func member(index *Index, owner memberid.ID) meili.IndexManager {
	return index.client.Index(index.uid(owner))
}

// seed adds documents to owner's Meilisearch index around [Index], which
// creates the index bare if it is missing, failing the test on an error.
func seed(t *testing.T, index *Index, owner memberid.ID, documents ...map[string]any) {
	t.Helper()
	key := fieldID
	task, err := member(index, owner).AddDocuments(t.Context(), documents, &meili.DocumentOptions{PrimaryKey: &key})
	require.NoError(t, index.wait(t.Context(), "seed", task, err))
}

// proxied returns a client for the package's Meilisearch through a proxy
// that calls before with each request, before passing it on.
func proxied(t *testing.T, before func(r *http.Request)) meili.ServiceManager {
	t.Helper()
	target, err := url.Parse(address)
	require.NoError(t, err)
	proxy := httputil.NewSingleHostReverseProxy(target)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		before(r)
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return meili.New(server.URL, clientOptions(masterKey, transport())...)
}

// bodyOf returns r's body, and leaves it to be read again. A body that cannot
// be read whole comes back cut short.
func bodyOf(r *http.Request) []byte {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body
}

// subjectsOf returns the subjects of the documents in each of uploads, the
// bodies of requests that add documents.
func subjectsOf(t *testing.T, uploads [][]byte) [][]string {
	t.Helper()
	subjects := make([][]string, len(uploads))
	for n, body := range uploads {
		for line := range bytes.Lines(body) {
			var d document
			require.NoError(t, json.Unmarshal(line, &d))
			subjects[n] = append(subjects[n], d.Subject)
		}
	}
	return subjects
}

// script answers each request with the next of statuses, the last one for
// good, without a network, and keeps each request's body. It is not safe
// for concurrent use.
type script struct {
	statuses []int
	bodies   []string
	// broken, when set, is the error reading each answer's body returns.
	broken error
}

// RoundTrip answers r from the script.
func (s *script) RoundTrip(r *http.Request) (*http.Response, error) {
	raw, err := io.ReadAll(r.Body)
	if closeErr := r.Body.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	status := s.statuses[min(len(s.bodies), len(s.statuses)-1)]
	s.bodies = append(s.bodies, string(raw))

	// The smallest search answer Meilisearch gives, for a search that found
	// nothing.
	body := io.NopCloser(strings.NewReader(`{"hits":[],"totalHits":0}`))
	if s.broken != nil {
		body = io.NopCloser(iotest.ErrReader(s.broken))
	}
	header := http.Header{"Content-Type": {"application/json"}}
	return &http.Response{StatusCode: status, Header: header, Body: body, Request: r}, nil
}

// failingRequest passes requests to next, but answers HTTP 500 to one of
// those with method and path: the one that comes after so many of them. It is
// not safe for concurrent use.
type failingRequest struct {
	method, path string
	after        int
	next         http.RoundTripper
	seen         int // how many of those it got so far
}

// RoundTrip passes r on, or fails it.
func (f *failingRequest) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != f.method || r.URL.Path != f.path {
		return f.next.RoundTrip(r)
	}
	f.seen++
	if f.seen != f.after+1 {
		return f.next.RoundTrip(r)
	}
	// The code of an error inside Meilisearch
	// (https://www.meilisearch.com/docs/reference/errors).
	body := io.NopCloser(strings.NewReader(`{"message":"","code":"internal","type":"internal","link":""}`))
	header := http.Header{"Content-Type": {"application/json"}}
	return &http.Response{StatusCode: http.StatusInternalServerError, Header: header, Body: body, Request: r}, nil
}

// scripted returns an index whose client is built with [clientOptions] and
// takes its answers from answers.
func scripted(answers http.RoundTripper) *Index {
	// A name in .invalid, which RFC 2606 keeps from ever resolving: no
	// request leaves the script.
	const placeholder = "http://meilisearch.invalid"
	index := New(Settings{URL: placeholder, Key: masterKey, IndexPrefix: newPrefix()})
	index.client = meili.New(placeholder, clientOptions(masterKey, answers)...)
	return index
}

// assertSettings checks that owner's index has the expected settings.
func assertSettings(t *testing.T, index *Index, owner memberid.ID) {
	t.Helper()
	settings, err := member(index, owner).GetSettings(t.Context())
	require.NoError(t, err)

	assert.Equal(t, []string{"subject", "from", "to", "cc", "body_text", "alt_text"}, settings.SearchableAttributes)
	assert.ElementsMatch(t, []string{
		"owner_user_id", "connected_account_id", "mailbox_ids", "conversation", "from_addresses", "internal_date", "has_attachment",
		"conversation_mailbox_ids", "conversation_flagged",
	}, settings.FilterableAttributes)
	assert.Empty(t, settings.SortableAttributes)
	assert.Equal(t, &meili.Pagination{MaxTotalHits: search.MaxTotal}, settings.Pagination)
	assert.Equal(t, []string{"words", "typo", "proximity", "attributeRank", "sort", "wordPosition", "exactness", "internal_date:desc"}, settings.RankingRules)
	assert.Equal(t, &meili.TypoTolerance{
		Enabled:             new(true),
		MinWordSizeForTypos: &meili.MinWordSizeForTypos{OneTypo: 5, TwoTypos: 9},
		DisableOnWords:      []string{},
		DisableOnAttributes: []string{},
		DisableOnNumbers:    new(true),
	}, settings.TypoTolerance)
}

// documentsOf returns documents as [Index.Upsert] takes them.
func documentsOf(documents ...search.Document) iter.Seq2[search.Document, error] {
	return func(yield func(search.Document, error) bool) {
		for _, d := range documents {
			if !yield(d, nil) {
				return
			}
		}
	}
}

// message returns a document in account with subject, a new ID, and a thread
// of its own.
func message(subject string) search.Document {
	id := uuid.New()
	return search.Document{
		ID:                 id,
		ThreadID:           "thread-" + id.String(),
		ConnectedAccountID: account,
		InternalDate:       time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC),
		Subject:            subject,
	}
}

// ids returns the IDs of result's hits, in order.
func ids(result search.Result) []uuid.UUID {
	out := []uuid.UUID{}
	for _, hit := range result.Hits {
		out = append(out, hit.ID)
	}
	return out
}
