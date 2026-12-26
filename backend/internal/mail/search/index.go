package search

import (
	"context"
	"errors"
	"iter"
	"time"
	"uuid"

	"amplop/internal/util/memberid"
)

// Document is one message as the index holds it: the text a search matches
// and the facts it filters on. The owner is not part of it: [Index.Upsert]
// takes the owner as its own argument.
type Document struct {
	ID                 uuid.UUID // the message
	ConnectedAccountID int64     // the account it synchronized from
	ThreadID           string    // the provider's thread; with the account, the message's conversation
	InternalDate       time.Time // when the provider received it
	Subject            string
	From               string   // name and address, e.g. "Asha K <asha.k@example.net>"
	To                 []string // each name and address
	CC                 []string // each name and address
	BodyText           string   // the text of the bodies a view shows; empty until the body is stored
	// FromAddresses are the addresses alone of the message's From, in its
	// order, as storage holds them, without empty ones.
	FromAddresses []string
	// HasAttachment is whether a view offers any of the message's parts as
	// a download, as [messagecontent.MessageTexts.HasAttachment] says;
	// false until the body is stored.
	HasAttachment bool
	// AltText is the text of the message's other text parts, e.g. the
	// plain-text alternative of HTML a view shows: found, but ranked below
	// [Document.BodyText]. It is a field of its own so that a stub such as
	// "View in browser" never stands in for HTML a reader sees, while the
	// words of an HTML message that is only images are still found in its
	// alternative.
	AltText string
	// The mailboxes the message is in, by amplop's IDs, Spam and Trash
	// included: the index holds every message, and a query decides which
	// mailboxes it leaves out.
	MailboxIDs []uuid.UUID
	// ConversationMailboxIDs are the mailboxes the message's conversation
	// is in, as lists place it, [conversation.Summary.Mailboxes]: a reply
	// in the inbox puts every message of its conversation there. Empty for
	// a message with no conversation, e.g. a thread's only draft.
	ConversationMailboxIDs []uuid.UUID
	// ConversationFlagged is whether the message's conversation is
	// starred, which any of its messages makes it.
	ConversationFlagged bool
}

// Scope is one place a search looks in, as the index tells places apart.
// A message is in it when its conversation is in any of InConversation, or
// any conversation when that is empty; is starred, when Flagged; and is
// itself in none of Exclude.
type Scope struct {
	InConversation []uuid.UUID
	Flagged        bool
	Exclude        []uuid.UUID
}

// Query is what a member searches for. The owner is not part of it: every
// [Index.Search] takes the owner as its own argument. Callers never write
// the index's own filters. Each filter holds for the message a search
// returns, so a conversation whose words are in one message and whose file
// is in another is not found, as in Gmail.
type Query struct {
	// Text is the member's words; empty matches every message. A word of
	// [OneTypoWordSize] letters or more also matches one typo away, and one
	// of [TwoTyposWordSize] or more two, but not a number that stands alone
	// or a word between quotes.
	Text     string
	Accounts []int64 // connected accounts to search; empty: all of the owner's
	// Scopes keeps messages in any of them; empty: every message.
	Scopes []Scope
	// From keeps messages whose From holds any of these addresses,
	// ignoring case as the index compares text; empty: any sender.
	From []string
	// Since and Before keep messages the provider received at or after
	// Since and before Before; a zero time leaves its end open.
	Since  time.Time
	Before time.Time
	// WithAttachment keeps only messages with an attachment, as
	// [Document.HasAttachment] says.
	WithAttachment bool
	Page           int // from 1
	PageSize       int // at least 1
}

// Result is one page of a search.
type Result struct {
	Hits  []Hit // the page's messages, most relevant first
	Total int   // matching conversations over every page, at most [MaxTotal]
}

// Hit is a message a search found: its conversation's best match, and
// where in its text the query matched. A match covers the word matched,
// or the typed start of a longer word, as a search-as-you-type prefix. An
// index may return matches that overlap or leave their text; the
// [Service] drops those that leave it and merges those that overlap.
type Hit struct {
	ID uuid.UUID
	// Subject is the message's subject as the index holds it, which
	// SubjectMatches count in.
	Subject        string
	SubjectMatches []Span
	// Excerpt is the part of the message's body text around its best
	// match, perhaps cut short at either end, which ExcerptMatches count
	// in; empty when the query matched no body text.
	Excerpt        string
	ExcerptMatches []Span
}

// ExcerptCut marks where a [Hit.Excerpt] was cut short.
const ExcerptCut = "\u2026" // the ellipsis

// Span is where a query matched a text: Length bytes from byte Start, of
// the text in UTF-8.
type Span struct {
	Start  int
	Length int
}

// MaxTotal is the most matches a search counts or pages through. Meilisearch's
// default; its docs warn that a higher limit slows every search.
const MaxTotal = 1000

// The shortest words, as typed, that still match with one typo and with
// two. Meilisearch's defaults. The description of Search Conversations
// states them, and the demo's search (site/demo/src/search.ts) copies them.
const (
	OneTypoWordSize  = 5
	TwoTyposWordSize = 9
)

// Errors for a search the index refuses before running it.
var (
	ErrNoOwner  = errors.New("search: no owner")
	ErrBadPage  = errors.New("search: page and page size must be at least 1")
	ErrBadRange = errors.New("search: the range's start is not before its end")
)

// ErrUnavailable is an index that did not answer, answered that it failed,
// or did not apply a change in time, e.g. while it restarts: asking again
// later may succeed. A change that failed so may still be applied later;
// [Index] says in what order.
var ErrUnavailable = errors.New("search: index unavailable")

// Index is the derived search index. It keeps each member's documents
// apart: every method but [Index.Owners] takes the owner, and reads or
// changes only that member's documents, whatever IDs it is given. Every
// method may be called again with the same input, e.g. by a job that
// retries, and leaves the index as one call would. Calls that overlap are not
// ordered against each other, though, and a repeated one counts anew: an
// upsert repeated after a delete of the same message brings it back, so a
// caller that may repeat an older write must order its writes itself.
//
// A method returns once the index has applied the change, so a later search
// sees it. It returns ctx's error, wrapped, when the caller gives up first,
// and an error wrapping [ErrUnavailable] when the index does not answer, or
// does not apply the change in time. A change the index took but did not
// apply in time may still be applied later, but before any change to the same
// owner's documents asked for after it. A change whose request got no answer
// may be applied later too, in no set order.
type Index interface {
	// Upsert adds owner's documents, replacing whole any of theirs with the
	// same ID. It reads documents as it writes, and holds only some at a
	// time, so they may be a whole mailbox. An error documents yields ends
	// it and is returned; the documents before it may be written. It also
	// fails when it finds that the index lost owner's documents while it
	// wrote, e.g. because it was replaced; a repeat writes them all. It
	// returns [ErrNoOwner], from [ValidateOwner], before reading any.
	Upsert(ctx context.Context, owner memberid.ID, documents iter.Seq2[Document, error]) error

	// Delete removes owner's documents with these message IDs; an ID owner
	// has no document for is not an error. It returns [ErrNoOwner], from
	// [ValidateOwner], before deleting.
	Delete(ctx context.Context, owner memberid.ID, ids []uuid.UUID) error

	// DeleteAccount removes every document of owner's connected account. It
	// returns [ErrNoOwner], from [ValidateOwner], before deleting.
	DeleteAccount(ctx context.Context, owner memberid.ID, accountID int64) error

	// Search returns one page of owner's messages that match every word of
	// query and all of its filters, and never another member's, even for
	// another member's account ID: at most one message per conversation,
	// its best match among those, or with no words its newest. Without
	// words, results come newest first, and hits carry no matches. It
	// returns [ErrNoOwner], [ErrBadPage], or [ErrBadRange], from
	// [ValidateQuery], before searching, and an error wrapping
	// [ErrUnavailable] when the index does not answer.
	Search(ctx context.Context, owner memberid.ID, query Query) (Result, error)

	// Owners returns, in no set order, every owner the index keeps
	// documents for: each owner written to since [Index.DeleteOwner] last
	// removed them, even one whose documents were all deleted since.
	Owners(ctx context.Context) ([]memberid.ID, error)

	// DocumentIDs returns the message IDs of all of owner's documents, in
	// no set order, and none for an owner the index keeps nothing for. It
	// returns [ErrNoOwner], from [ValidateOwner], before reading.
	DocumentIDs(ctx context.Context, owner memberid.ID) ([]uuid.UUID, error)

	// DeleteOwner removes owner and all of their documents, so
	// [Index.Owners] no longer returns them; an owner the index keeps
	// nothing for is not an error. It returns [ErrNoOwner], from
	// [ValidateOwner], before deleting.
	DeleteOwner(ctx context.Context, owner memberid.ID) error
}

// ValidateOwner holds an owner to the rule every [Index] checks before it
// uses one. It returns [ErrNoOwner] when owner is not a user ID.
func ValidateOwner(owner memberid.ID) error {
	// User IDs start at 1 (an identity column), so 0 is an owner left unset.
	if owner.Int64() < 1 {
		return ErrNoOwner
	}
	return nil
}

// ValidateRange holds a search's received-date range to the rule every
// [Index] checks before it runs one. It returns [ErrBadRange] when since is
// not before before, a range nothing is in; a zero time leaves its end
// open.
func ValidateRange(since, before time.Time) error {
	if !since.IsZero() && !before.IsZero() && !since.Before(before) {
		return ErrBadRange
	}
	return nil
}

// ValidateQuery holds a search to the rules every [Index] checks before it
// runs one. It returns [ErrNoOwner] from [ValidateOwner], [ErrBadPage]
// when the page or the page size is below 1, and [ErrBadRange] from
// [ValidateRange].
func ValidateQuery(owner memberid.ID, query Query) error {
	if err := ValidateOwner(owner); err != nil {
		return err
	}
	if query.Page < 1 || query.PageSize < 1 {
		return ErrBadPage
	}
	return ValidateRange(query.Since, query.Before)
}
