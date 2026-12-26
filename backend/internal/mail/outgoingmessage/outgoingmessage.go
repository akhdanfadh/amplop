// Package outgoingmessage sends members' messages, new ones and replies,
// from their connected accounts, and keeps what became of each.
package outgoingmessage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
	"uuid"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/provider"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/memberid"
)

// Errors a caller shows the member. None includes an address or any other
// part of the message.
var (
	// ErrNotFound means the member has no message with that ID, including
	// one another member sent.
	ErrNotFound = errors.New("outgoing message not found")
	// ErrAnsweredNotFound means the member has no synchronized message with
	// the ID a reply answers, including one another member's account holds,
	// or one deleted since.
	ErrAnsweredNotFound = errors.New("answered message not found")
	// ErrThrottled means the member asked to send too many messages recently;
	// it comes wrapped in an [*attemptlimit.Error] that says how long to wait.
	ErrThrottled = errors.New("too many messages sent recently")
	// ErrKeyReused means a request's idempotency key already saved another
	// of the member's messages: other content, another sending account, or
	// another answered message.
	ErrKeyReused = errors.New("idempotency key already used for another message")
	// ErrNotSendableAgain means the message is waiting, sending, or sent, so
	// sending it again could send it twice.
	ErrNotSendableAgain = errors.New("only a failed or unknown message can be sent again")
	// ErrSentAgainOtherwise means the message was already sent again with
	// other content than a request's edits, so the edits would make a
	// second copy.
	ErrSentAgainOtherwise = errors.New("message already sent again with other content")
	// ErrReplySubject means edits to a reply change its subject, which
	// threads it with the message it answers.
	ErrReplySubject = errors.New("a reply's subject cannot change")
	// ErrNotDismissible means the message is waiting, sending, or sent, so
	// it never waited on the member to give it up.
	ErrNotDismissible = errors.New("only a failed or unknown message can be dismissed")
)

// Action is what a member can ask of one of their messages.
type Action string

const (
	// ActionSendAgain is [Service.SendAgain].
	ActionSendAgain Action = "send-again"
	// ActionDismiss is [Service.Dismiss].
	ActionDismiss Action = "dismiss"
)

// Actions are every [Action], in the order the API lists them.
var Actions = []Action{ActionSendAgain, ActionDismiss}

// The member's send limit counts every message saved to send, from any of
// their accounts, including one sent again.
//
// DESIGN: Gmail limits each account, but not what the members of one
// instance share: its Google client's quota and standing, and the send
// queue. A person writing by hand stays far below the short window, while a
// runaway client is stopped within seconds and then held to 2 a minute. The
// long window stays under the 500 messages a day Gmail allows a personal
// account, even all from one account, so one member's loop is stopped
// before Gmail blocks the account for up to a day, in Gmail itself too. It
// is no guarantee: Gmail counts the account's mail from every client, and
// several members may connect one Google account. Only the member can use
// their limit up.
var (
	shortSendLimit = attemptlimit.Limit{Window: 15 * time.Minute, Max: 30}
	longSendLimit  = attemptlimit.Limit{Window: 24 * time.Hour, Max: 200}

	// sendLimits are both: what judges an attempt also says how long it
	// counts, so no limit can miss an attempt that expired too early.
	sendLimits = []attemptlimit.Limit{shortSendLimit, longSendLimit}
)

// SendLimits returns the member's send limit: its short window and its
// long one.
func SendLimits() (attemptlimit.Limit, attemptlimit.Limit) {
	return shortSendLimit, longSendLimit
}

// MaxListed bounds [Service.List]: the outstanding messages, which it lists
// first, then the newest of the rest.
const MaxListed = 50

// Status is how far sending a message has got.
type Status string

// A message is saved waiting, then sending while a send runs, and ends sent,
// failed, or unknown.
const (
	// StatusWaiting is saved, with no send started.
	StatusWaiting Status = "waiting"
	// StatusSending is a send in progress, before Gmail answered.
	StatusSending Status = "sending"
	// StatusSent is accepted by Gmail.
	StatusSent Status = "sent"
	// StatusFailed is not sent, for the message's [Failure].
	StatusFailed Status = "failed"
	// StatusUnknown is a send that may have reached Gmail, with no answer
	// saying whether it did.
	StatusUnknown Status = "unknown"
)

// Failure is why a message ended [StatusFailed].
type Failure string

// Each failure asks something different of the member, so each is its own.
const (
	// FailureRefused is Gmail refusing the message, e.g. a recipient it
	// cannot deliver to.
	FailureRefused Failure = "refused"
	// FailureSendingLimit is Gmail's daily sending limit for the account,
	// which lasts hours.
	FailureSendingLimit Failure = "sending-limit"
	// FailureNeedsReconnect is Google refusing the account's token.
	FailureNeedsReconnect Failure = "needs-reconnect"
	// FailureTokenUnreadable is a token amplop can no longer decrypt, e.g. its
	// key was removed; reconnecting saves a new one.
	FailureTokenUnreadable Failure = "token-unreadable"
	// FailureDeactivated is the account's member being deactivated.
	FailureDeactivated Failure = "deactivated"
	// FailureSenderChanged is Gmail naming another address for the account
	// than the message's [Message.From], e.g. after Google renamed it.
	FailureSenderChanged Failure = "sender-changed"
	// FailureGaveUp is every attempt ending without the message sent, e.g.
	// Google unreachable for longer than the retries last.
	FailureGaveUp Failure = "gave-up"
)

// Content is what a member writes: recipients, subject, and a plain text
// body. A list with no addresses is empty, never nil.
type Content struct {
	To      []string
	Cc      []string
	Bcc     []string
	Subject string
	Body    string
}

// Draft is a message a member asks to send from their account
// [Draft.ConnectedAccountID].
type Draft struct {
	ConnectedAccountID int64
	// IdempotencyKey is the client's key for this one draft, the same for
	// every request that tries to send it, so a repeat saves no second
	// message.
	IdempotencyKey uuid.UUID
	Content
}

// Message is an outgoing message as saved.
type Message struct {
	// ID is amplop's own, random, so a URL that names the message tells
	// nothing of how many there are.
	ID uuid.UUID
	// ConnectedAccountID is the sending account, whose owner owns the message.
	ConnectedAccountID int64
	// From is the sending account's address when the message was saved,
	// kept though a reconnect may change the account's.
	From string
	Content
	// AmplopMessageID is the ID amplop gave the message, an RFC 5322
	// Message-ID with its angle brackets, sent as its X-Amplop-Message-Id and
	// Message-ID headers. Gmail replaces the Message-ID; synchronized mail
	// keeps the one Gmail sent.
	AmplopMessageID string
	Threading
	Status Status
	// Failure is set only when [Message.Status] is [StatusFailed].
	Failure Failure
	// ProviderMessageID is Gmail's ID for the message, set once it is sent.
	ProviderMessageID string
	// ProviderThreadID is Gmail's ID for the message's thread: for a reply
	// from the answered message's account, the thread it is sent into, set
	// when saved; for any other message, set once it is sent.
	ProviderThreadID string
	CreatedAt        time.Time
	// SentAt is when Gmail accepted the message; nil until then.
	SentAt *time.Time
	// SentAgainAs is the copy the member sent again of this failed or
	// unknown message; nil until then.
	SentAgainAs *uuid.UUID
	// DismissedAt is when the member dismissed this failed or unknown
	// message, so it no longer waits on them; nil until then.
	DismissedAt *time.Time
	// AllowedActions are the actions [Service] accepts for the message now,
	// worked out when it was read, never saved.
	AllowedActions []Action
}

// allowedActions returns the actions accepted for message now, sent from
// account, the zero value once a disconnect deleted it; offered says whether
// its provider's client is set up, which every send needs. Sending it again
// needs it failed or unknown, and account's [connectedaccount.ActionSend],
// unless it was already sent again: that returns the same copy before the
// account is read. Dismissing it needs it [Message.Outstanding] and ended,
// and nothing of its account or provider, as it sends nothing.
//
// DESIGN: the member's send limit and deactivation are left to the
// refusal: both are the member's, not the message's, and the limit lifts
// with time, which the refusal's wait says.
func allowedActions(message Message, account connectedaccount.Account, offered bool) []Action {
	var actions []Action
	if sendableAgainNow(message, account, offered) {
		actions = append(actions, ActionSendAgain)
	}
	if sendableAgain(message.Status) && message.Outstanding() {
		actions = append(actions, ActionDismiss)
	}
	return actions
}

// sendableAgainNow reports whether [Service.SendAgain] accepts message now,
// as [allowedActions] describes.
func sendableAgainNow(message Message, account connectedaccount.Account, offered bool) bool {
	if !offered || !sendableAgain(message.Status) {
		return false
	}
	return message.SentAgainAs != nil || slices.Contains(account.AllowedActions(offered), connectedaccount.ActionSend)
}

// sendableAgain reports whether a message in status can be sent again:
// waiting or sending would make two sends of one message, and a sent
// message reached its recipients.
func sendableAgain(status Status) bool {
	return status == StatusFailed || status == StatusUnknown
}

// Reply reports whether m answers another message: it carries threading
// headers. A reply to a message with no Message-ID amplop may write has none,
// and threads only by Gmail's thread ID, when sent from the answered
// message's account.
func (m Message) Reply() bool {
	return m.InReplyTo != "" || len(m.References) > 0
}

// Outstanding reports whether m still needs its member: waiting or being
// sent, or ended failed or unknown and neither sent again nor dismissed.
// ListOutgoingMessages in mailstore's queries orders by the
// same rule, so no client needs its own copy (AGENTS.md, "API contract").
func (m Message) Outstanding() bool {
	switch m.Status {
	case StatusWaiting, StatusSending:
		return true
	case StatusFailed, StatusUnknown:
		return m.SentAgainAs == nil && m.DismissedAt == nil
	case StatusSent:
		return false
	}
	return false
}

// Threading is what threads a reply with the message it answers: its
// In-Reply-To and References headers (RFC 5322 section 3.6.4), each msg-id
// with its angle brackets and [msgid.Writable]. A new message has neither.
type Threading struct {
	// InReplyTo is the answered message's Message-ID, or empty when it has
	// none that can be written.
	InReplyTo string
	// References is the thread's msg-ids, oldest first, at most
	// [msgid.MaxReferences]; empty, never nil, when there are none.
	References []string
}

// Service applies the rules for outgoing messages. It saves a member's
// messages, and sends each in steps a job runs in order, repeating one that
// returns an error: [Service.PrepareSend], then [Service.SendPrepared], and
// after an unanswered send, [Service.CheckSent]; and [Service.GiveUpSend]
// when a step keeps failing. A step takes a message's ID and no member, so
// only the job calls it, never a member's request.
//
// DESIGN: the message's status is the record of where sending got, so each
// step reads it first and a step run again after a crash does what is left.
// [StatusSending] means a request may have reached Gmail: a send is never
// repeated after it, only checked. What a step that sends relies on, the
// sender's address and an active member, is checked in that step, since DBOS
// reuses an earlier step's result after a restart however long ago it ran.
type Service struct {
	storage   Storage
	accounts  *connectedaccount.Service
	connector Connector
	now       func() time.Time
}

// New returns the service on storage, reading sending accounts and their
// tokens through accounts, sending through connector, and counting the send
// limit and dating messages by now.
func New(storage Storage, accounts *connectedaccount.Service, connector Connector, now func() time.Time) *Service {
	return &Service{storage: storage, accounts: accounts, connector: connector, now: now}
}

// Create saves draft as memberID's message, waiting to be sent, and returns
// it. A repeat of a draft's idempotency key returns the message the first
// saved, when it asks for the same content from the same account.
//
// It returns [provider.ErrNotConfigured] when Gmail is not offered,
// [connectedaccount.ErrNotFound] when memberID has no account
// draft.ConnectedAccountID, [connectedaccount.ErrNeedsReconnect] when that
// account needs a reconnect, an error wrapping
// [connectedaccount.ErrTokenUnreadable] when no key opens its token,
// [ErrKeyReused] when the key saved another message,
// [connectedaccount.ErrDeactivated], an [*attemptlimit.Error] wrapping
// [ErrThrottled], and the content errors of [Content]'s rules:
// [ErrNoRecipients], a [*TooManyRecipientsError], a [*RecipientError],
// [ErrSubjectInvalid], or [ErrBodyInvalid].
func (s *Service) Create(ctx context.Context, memberID memberid.ID, draft Draft) (Message, error) {
	request := Request{AccountID: draft.ConnectedAccountID, Key: draft.IdempotencyKey}
	message, err := s.create(ctx, memberID, request, draft.Content)
	if err != nil {
		return Message{}, err
	}
	return s.withAllowedActions(ctx, memberID, message)
}

// create saves content as memberID's message for request, as
// [Service.Create] and [Service.Reply] describe.
func (s *Service) create(ctx context.Context, memberID memberid.ID, request Request, content Content) (Message, error) {
	// 1. Refuse every send while Gmail is not offered, before anything
	// else, so a request is refused alike whatever it holds: no worker would
	// send a saved message.
	if !s.accounts.Offers(provider.Gmail) {
		return Message{}, provider.ErrNotConfigured
	}

	// 2. Refuse content that cannot be sent before any storage.
	content, err := parseContent(content)
	if err != nil {
		return Message{}, err
	}

	// 3. With the member and account held, refuse what would only fail or
	// go over the limit, and save. A repeated request, e.g. one whose answer
	// was lost, gets the message the first saved, found before the limit,
	// so a repeat is never refused for the attempt it repeats.
	attempt := s.attempt(memberID)
	message, repeated, err := s.storage.InsertOutgoingMessage(ctx, attempt, request, func(state CreateState) (NewMessage, error) {
		if err := s.checkSender(memberID, state.Sender); err != nil {
			return NewMessage{}, err
		}
		next, err := newMessage(state.Sender, state.Attempts, attempt.CreatedAt, content)
		if err != nil || state.Answered == nil {
			return next, err
		}
		return replyTo(next, state.Sender, *state.Answered), nil
	})
	if err != nil {
		return Message{}, err
	}
	if repeated == nil {
		return message, nil
	}

	// 4. Refuse a key that saved another message. A reply's subject is the
	// answered message's, not the request's. The IETF Idempotency-Key draft
	// refuses a key reused with another payload
	// (draft-ietf-httpapi-idempotency-key-header, section 2.2).
	if request.AnsweredID != nil {
		content.Subject = message.Subject
	}
	if repeated.AccountID != request.AccountID || !sameAnswered(repeated.AnsweredID, request.AnsweredID) || !sameContent(message.Content, content) {
		return Message{}, ErrKeyReused
	}
	return message, nil
}

// SendAgain saves a copy of memberID's failed or unknown message messageID,
// waiting to be sent from the same account with a new ID and Message-ID, and
// returns it. edits, when not nil, is the copy's content, checked as a new
// message's; nil copies the original's. A reply's copy keeps its threading
// and subject. Sending a message again a second time returns the same copy.
//
// It returns [provider.ErrNotConfigured] when Gmail is not offered,
// [ErrNotFound] when memberID has no such message, [ErrNotSendableAgain]
// when it did not end failed or unknown, [ErrSentAgainOtherwise] when it
// was sent again with other content than edits, [ErrReplySubject] when edits
// change a reply's subject, [connectedaccount.ErrNeedsReconnect] when its
// account needs a reconnect, an error wrapping
// [connectedaccount.ErrTokenUnreadable] when no key opens its token,
// [connectedaccount.ErrDeactivated], an [*attemptlimit.Error] wrapping
// [ErrThrottled], and the content errors of [Content]'s rules for edits.
//
// DESIGN: Edit and send is Send again with edits, so one operation links
// a failed message to whatever replaced it, and its page and the Outbox
// count follow that link.
func (s *Service) SendAgain(ctx context.Context, memberID memberid.ID, messageID uuid.UUID, edits *Content) (Message, error) {
	// 1. Refuse while Gmail is not offered, as [Service.Create] does.
	if !s.accounts.Offers(provider.Gmail) {
		return Message{}, provider.ErrNotConfigured
	}

	// 2. Refuse content that cannot be sent before any storage.
	if edits != nil {
		parsed, err := parseContent(*edits)
		if err != nil {
			return Message{}, err
		}
		edits = &parsed
	}

	// 3. With the member and the account held, refuse what would only
	// fail or go over the limit, and save.
	attempt := s.attempt(memberID)
	copied, repeated, err := s.storage.InsertOutgoingMessageCopy(ctx, attempt, messageID, func(state CopyState) (NewMessage, error) {
		original := state.Original
		if !sendableAgain(original.Status) {
			return NewMessage{}, ErrNotSendableAgain
		}
		content := original.Content
		if edits != nil {
			// The subject threads a reply as its headers do: Gmail adds a
			// message to a thread only when the subjects match.
			if original.Reply() && edits.Subject != original.Subject {
				return NewMessage{}, ErrReplySubject
			}
			content = *edits
		}
		if err := s.checkSender(memberID, state.Sender); err != nil {
			return NewMessage{}, err
		}
		// The account's address now, which a send that failed
		// sender-changed has saved.
		next, err := newMessage(state.Sender, state.Attempts, attempt.CreatedAt, content)
		if err != nil {
			return NewMessage{}, err
		}
		// A reply's copy answers the same message, in the same thread: the
		// account is the original's.
		next.Threading = original.Threading
		next.ProviderThreadID = original.ProviderThreadID
		return next, nil
	})
	if err != nil {
		return Message{}, err
	}
	if !repeated {
		return s.withAllowedActions(ctx, memberID, copied)
	}

	// 4. A copy saved earlier is returned for a repeat of the request that
	// saved it, e.g. one whose answer was lost; edits it doesn't hold
	// would be lost.
	if edits != nil && !sameContent(copied.Content, *edits) {
		return Message{}, ErrSentAgainOtherwise
	}
	return s.withAllowedActions(ctx, memberID, copied)
}

// Dismiss marks memberID's failed or unknown message messageID dismissed, so
// it no longer waits on the member ([Message.Outstanding]), and returns it.
// The message keeps its status and can still be sent again. Dismissing a
// message already dismissed or sent again returns it unchanged: it already
// waits on no one.
//
// It returns [ErrNotFound] when memberID has no such message, and
// [ErrNotDismissible] when it is waiting, sending, or sent.
func (s *Service) Dismiss(ctx context.Context, memberID memberid.ID, messageID uuid.UUID) (Message, error) {
	message, err := s.storage.DismissOutgoingMessage(ctx, memberID, messageID, s.now().UTC(), func(message Message) (bool, error) {
		if !sendableAgain(message.Status) {
			return false, ErrNotDismissible
		}
		return message.Outstanding(), nil
	})
	if err != nil {
		return Message{}, err
	}
	return s.withAllowedActions(ctx, memberID, message)
}

// Get returns memberID's message messageID, or [ErrNotFound] when memberID
// has no such message.
func (s *Service) Get(ctx context.Context, memberID memberid.ID, messageID uuid.UUID) (Message, error) {
	message, err := s.storage.ReadOutgoingMessage(ctx, memberID, messageID)
	if err != nil {
		return Message{}, err
	}
	return s.withAllowedActions(ctx, memberID, message)
}

// List returns at most [MaxListed] of memberID's messages, each with an
// empty [Content.Body]: the outstanding ones ([Message.Outstanding]) first,
// so newer finished ones never push one out, then the rest, each newest
// first. Past [MaxListed] outstanding, the oldest of those are left out.
func (s *Service) List(ctx context.Context, memberID memberid.ID) ([]Message, error) {
	messages, err := s.storage.ListOutgoingMessages(ctx, memberID, MaxListed)
	if err != nil {
		return nil, err
	}
	if err := s.withAllAllowedActions(ctx, memberID, messages); err != nil {
		return nil, err
	}
	return messages, nil
}

// withAllowedActions returns memberID's message with its
// [Message.AllowedActions] as of now, or the error of reading its account.
func (s *Service) withAllowedActions(ctx context.Context, memberID memberid.ID, message Message) (Message, error) {
	messages := []Message{message}
	if err := s.withAllAllowedActions(ctx, memberID, messages); err != nil {
		return Message{}, err
	}
	return messages[0], nil
}

// withAllAllowedActions sets each of memberID's messages'
// [Message.AllowedActions] as of now, from one read of memberID's accounts,
// or returns the error of that read.
func (s *Service) withAllAllowedActions(ctx context.Context, memberID memberid.ID, messages []Message) error {
	accounts, err := s.accounts.List(ctx, memberID)
	if err != nil {
		return fmt.Errorf("read sending accounts: %w", err)
	}
	offered := s.accounts.Offers(provider.Gmail)
	for i := range messages {
		var sender connectedaccount.Account
		for _, account := range accounts {
			if account.ID == messages[i].ConnectedAccountID {
				sender = account
			}
		}
		messages[i].AllowedActions = allowedActions(messages[i], sender, offered)
	}
	return nil
}

// attempt returns memberID's attempt to send now.
func (s *Service) attempt(memberID memberid.ID) Attempt {
	return Attempt{MemberID: memberID, Span: attemptlimit.NewSpan(s.now().UTC(), sendLimits...)}
}

// checkSender returns [connectedaccount.ErrNeedsReconnect] when Google
// refused memberID's sender's token, an error wrapping
// [connectedaccount.ErrTokenUnreadable] when no key opens it, and nil when
// a send from it can go out.
//
// DESIGN: both refusals come before the send limit: a send would only fail,
// so the member hears it now and reconnects, and the attempt is not
// counted.
func (s *Service) checkSender(memberID memberid.ID, sender Sender) error {
	if sender.NeedsReconnect {
		return connectedaccount.ErrNeedsReconnect
	}
	return s.accounts.CheckToken(memberID, sender.ConnectedAccountID, sender.Credential)
}

// newMessage returns content as a message to save from sender, dated now,
// or an [*attemptlimit.Error] wrapping [ErrThrottled] when the member's
// attempts leave no room at now.
func newMessage(sender Sender, attempts []time.Time, now time.Time, content Content) (NewMessage, error) {
	if wait := attemptlimit.Wait(attempts, now, sendLimits...); wait > 0 {
		return NewMessage{}, &attemptlimit.Error{Err: ErrThrottled, Wait: wait}
	}
	messageID, err := newMessageID(sender.Email)
	if err != nil {
		return NewMessage{}, err
	}
	return NewMessage{From: sender.Email, Content: content, AmplopMessageID: messageID, Threading: Threading{References: []string{}}, CreatedAt: now}, nil
}

// sameAnswered reports whether a and b name the same answered message, or
// both none.
func sameAnswered(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// sameContent reports whether a and b are the same recipients, in order,
// subject, and body.
func sameContent(a, b Content) bool {
	return slices.Equal(a.To, b.To) && slices.Equal(a.Cc, b.Cc) && slices.Equal(a.Bcc, b.Bcc) &&
		a.Subject == b.Subject && a.Body == b.Body
}
