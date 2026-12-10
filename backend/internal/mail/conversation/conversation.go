package conversation

import (
	"errors"
	"log/slog"
	"slices"
	"time"
	"uuid"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
)

// Errors a caller shows the member.
var (
	// ErrNotFound means the member has no conversation with that ID,
	// including one of another member's accounts.
	ErrNotFound = errors.New("conversation not found")
	// ErrLabelNotFound means the member has no label with the place's ID:
	// a mailbox of theirs with no role that they made.
	ErrLabelNotFound = errors.New("label not found")
	// ErrAccountNotFound means the member has no connected account with the
	// filter's ID.
	ErrAccountNotFound = errors.New("connected account not found")
	// ErrInvalidPlace means a place is neither a view's name nor a mailbox
	// ID.
	ErrInvalidPlace = errors.New("place is neither a view nor a mailbox ID")
	// ErrInvalidLimit means a page's size is outside 1 to [MaxLimit].
	ErrInvalidLimit = errors.New("page size out of range")
)

// Page sizes: the web app loads pages of [DefaultLimit] and asks for one
// more row to learn whether another page follows.
const (
	DefaultLimit = 50
	MaxLimit     = 100
)

// EveryAccount is the account a query names to list every account of the
// member.
const EveryAccount int64 = 0

// View is one of the places every account has, by its name in URLs.
type View string

// The views every account has.
const (
	ViewInbox   View = "inbox"
	ViewStarred View = "starred"
	ViewSent    View = "sent"
	ViewAll     View = "all"   // every visible conversation: neither Spam nor Trash
	ViewSpam    View = "spam"  // the junk role
	ViewTrash   View = "trash" // the trash role
)

// Views lists every view, in a fixed order.
var Views = []View{ViewInbox, ViewStarred, ViewSent, ViewAll, ViewSpam, ViewTrash}

// Place is where a list of conversations is: a view, or one of the
// member's labels by its mailbox ID. Exactly one is set.
type Place struct {
	View    View
	Mailbox uuid.UUID
}

// ParsePlace returns the place text names: a view's name, or a mailbox
// ID. It returns [ErrInvalidPlace] for anything else.
func ParsePlace(text string) (Place, error) {
	for _, view := range Views {
		if text == string(view) {
			return Place{View: view}, nil
		}
	}
	id, err := uuid.Parse(text)
	if err != nil || id == uuid.Nil() {
		return Place{}, ErrInvalidPlace
	}
	return Place{Mailbox: id}, nil
}

// String returns the place as [ParsePlace] reads it.
func (p Place) String() string {
	if p.View != "" {
		return string(p.View)
	}
	return p.Mailbox.String()
}

// Conversation is one row of a list: what its visible messages, or its
// Spam and Trash ones, add up to.
type Conversation struct {
	ID        uuid.UUID
	AccountID int64
	// LatestDate is its newest message's [mailsync.Message.InternalDate],
	// which lists sort by, newest first, then by ID.
	LatestDate time.Time
	// Subject is its oldest message's, as sent: the original's, or a
	// reply's, with its "Re:", when the original is not copied.
	Subject string
	// Preview is its newest message's.
	Preview string
	// LatestFrom is its newest message's From, perhaps empty.
	LatestFrom []mailsync.Address
	// Participants are its messages' senders in date order, each address
	// once, at most 10.
	Participants []mailsync.Address
	MessageCount int
	// Unread is whether a message is not seen.
	Unread bool
	// Flagged is whether a message is starred.
	Flagged bool
	// The places it is in. The Starred view lists it when
	// [Conversation.Flagged] and [Conversation.InAllMail].
	InInbox   bool
	InSent    bool
	InSpam    bool
	InTrash   bool
	InAllMail bool
	// LabelIDs are the member's own mailboxes it is in, in a stable order,
	// by name.
	LabelIDs []uuid.UUID
}

// In reports whether a list of place shows c: a view by c's places, Starred
// when c is starred and in All mail, and a label when c is in it.
func (c Conversation) In(place Place) bool {
	switch place.View {
	case ViewInbox:
		return c.InInbox
	case ViewStarred:
		return c.Flagged && c.InAllMail
	case ViewSent:
		return c.InSent
	case ViewAll:
		return c.InAllMail
	case ViewSpam:
		return c.InSpam
	case ViewTrash:
		return c.InTrash
	case "":
		return slices.Contains(c.LabelIDs, place.Mailbox)
	}
	return false
}

// Source is where a conversation comes from: its account's provider and
// address, and its thread there.
type Source struct {
	Provider connectedaccount.ProviderName
	Address  string
	ThreadID string
}

// Detail is one conversation as [Service.Get] returns it.
type Detail struct {
	Conversation Conversation
	Source       Source
	// Messages are its thread's messages, oldest first.
	Messages []Message
	// ProviderURL is where its provider's own web app shows it, empty when
	// the provider has none.
	ProviderURL string
}

// Cursor is the row a page continues from: its date and ID. The zero ID
// continues below every row of its date, so the page holds only older
// dates.
type Cursor struct {
	Date time.Time
	ID   uuid.UUID
}

// Query asks for one page of a place's conversations.
type Query struct {
	Place Place
	// Account limits the page to one account; [EveryAccount] lists all.
	Account int64
	// Before is the last, oldest row of the page before, and the page
	// holds older rows; nil starts at the newest.
	Before *Cursor
	// Limit is how many rows to return, at most.
	Limit int
}

// PlaceCount is how many conversations of one account's place are unread.
type PlaceCount struct {
	Account int64
	Place   Place
	// Name is a label's own name, as [mailsync.Mailbox.Name]; empty for a
	// view.
	Name string
	// Parent is the label a label nests under, one of the same account's
	// own labels; [uuid.Nil] for a view and a label at the top.
	Parent uuid.UUID
	Unread int
}

// Service answers a member's reads of their conversations, and applies
// their actions and changes at the provider, then writes what it answers.
type Service struct {
	storage  Storage
	accounts *connectedaccount.Service
	syncs    *mailsync.Service
	provider Provider
	logger   *slog.Logger
}

// New returns a [Service] that reads with storage, takes access tokens
// from accounts, writes the provider's answers through syncs, calls
// provider, and logs to logger.
func New(storage Storage, accounts *connectedaccount.Service, syncs *mailsync.Service, provider Provider, logger *slog.Logger) *Service {
	return &Service{storage: storage, accounts: accounts, syncs: syncs, provider: provider, logger: logger}
}
