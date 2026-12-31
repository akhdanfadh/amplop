// Package meilisearch implements [search.Index] on Meilisearch Community
// Edition, with its official Go client, meilisearch-go.
package meilisearch

import (
	"net/http"
	"strconv"
	"time"

	meili "github.com/meilisearch/meilisearch-go"

	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

const (
	// listLimit is how many indexes [Index.Prepare] asks for at a time.
	listLimit = 100

	// documentPage is how many document IDs [Index.DocumentIDs] asks for at
	// a time: IDs alone, so a page stays small.
	documentPage = 1000

	// maxRetries is how many more times the client sends a request answered
	// 502, 503 or 504.
	maxRetries = 3

	// requestTimeout is how long one request may take, from connecting to the
	// last byte of the answer, each of the client's retries anew. It is the
	// only end of a request whose answer is lost, since a job sets none; a
	// search's own deadline is shorter. The largest upload of documents is a
	// batch of [maxBatchBytes]. It does not bound the wait for a task, which
	// asks again and again; [taskTimeout] does.
	requestTimeout = time.Minute
)

// The index's fields.
const (
	fieldID        = "id"
	fieldOwner     = "owner_user_id"
	fieldAccount   = "connected_account_id"
	fieldSubject   = "subject"
	fieldFrom      = "from"
	fieldTo        = "to"
	fieldCC        = "cc"
	fieldBodyText  = "body_text"
	fieldAltText   = "alt_text"
	fieldMailboxes = "mailbox_ids"
	// The message's conversation: its account and the provider's thread
	// ID, which a search returns one message of.
	fieldConversation = "conversation"
	fieldDate         = "internal_date"
	// Every address of the message's From, as storage holds it.
	fieldFromAddresses = "from_addresses"
	fieldAttachment    = "has_attachment"
	// The mailboxes of the message's conversation, and whether it is
	// starred: where lists place the conversation.
	fieldConversationMailboxes = "conversation_mailbox_ids"
	fieldConversationFlagged   = "conversation_flagged"
)

// Index is the message index on one Meilisearch server: one Meilisearch
// index per member. It is safe for concurrent use.
//
// DESIGN: a member's documents live in an index of their own, so a call
// that forgets a filter, or a filter that is wrong, still reaches only the
// one member's documents, and an unset owner names an index that does not
// exist. It cannot catch a caller that names another member as owner:
// that member's index answers, so the caller passes the signed-in member.
// The cost is settings applied to every member's index: at startup, and
// before every upsert, which may create the index. Searches and
// account deletes also filter on the owner inside each index, as a second
// guard, should a document ever reach the wrong one.
type Index struct {
	client        meili.ServiceManager
	prefix        string
	listLimit     int64
	documentPage  int64
	maxBatchBytes int
	settings      meili.Settings
}

// Settings say which Meilisearch server holds the index, how to sign in to
// it, and how its indexes are named.
type Settings struct {
	URL string // the server's origin, e.g. http://meilisearch:7700
	Key sensitive.Text
	// IndexPrefix starts each member's index's name, which ends in the
	// member's user ID, e.g. messages_ for messages_42.
	IndexPrefix string
}

// New returns the index on the Meilisearch server in settings, signing
// requests with their key. It connects on the first call.
func New(settings Settings) *Index {
	client := meili.New(settings.URL, clientOptions(settings.Key, transport())...)
	return &Index{client: client, prefix: settings.IndexPrefix, listLimit: listLimit, documentPage: documentPage, maxBatchBytes: maxBatchBytes, settings: indexSettings()}
}

// Close closes the connections the index keeps to Meilisearch between calls. A
// call still running goes on, and a later one connects again.
func (i *Index) Close() {
	i.client.Close()
}

// clientOptions returns the client's options: it signs requests with key,
// sends them over transport, sends a request answered 502, 503, or 504 again,
// up to [maxRetries] times, and gives each up after [requestTimeout].
func clientOptions(key sensitive.Text, transport http.RoundTripper) []meili.Option {
	// Sending again is safe: every method may be repeated with the same
	// input, and a member's documents have one writer at a time (the search
	// queue's partition), so none of theirs lands between a send and its
	// resend. Prepare, the one write outside it, sends the same settings
	// every time.
	//
	// The README names the default statuses but not the default count, so
	// both are set.
	//
	// NOTE: the client documents neither how long it waits between tries
	// nor that a wait ends with the call's context. amplop relies only on
	// the wait ending: TestRetries checks it on each upgrade.
	retriedStatuses := []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout}
	return []meili.Option{
		meili.WithAPIKey(key.Reveal()),
		meili.WithCustomRetries(retriedStatuses, maxRetries),
		meili.WithCustomClient(&http.Client{Timeout: requestTimeout, Transport: transport}),
	}
}

// transport returns the connections an [Index] keeps to Meilisearch: Go's
// defaults, but as many idle ones as they allow in all, since they all go to
// one server and searches run side by side.
func transport() http.RoundTripper {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConnsPerHost = t.MaxIdleConns
	return t
}

// uid returns the name of owner's index.
func (i *Index) uid(owner memberid.ID) string {
	return i.prefix + decimal(owner.Int64())
}

// decimal returns id as the string the index stores it as.
func decimal(id int64) string {
	return strconv.FormatInt(id, 10)
}
