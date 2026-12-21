package outgoingmessage

import (
	"context"
	"time"
	"uuid"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/util/memberid"
)

// Storage keeps outgoing messages.
type Storage interface {
	// InsertOutgoingMessage, in one transaction:
	//  1. locks the member attempt.MemberID, so their attempts are counted
	//     one at a time, returning [connectedaccount.ErrDeactivated] when
	//     they are deactivated;
	//  2. returns the message the member saved with request.Key, when there
	//     is one, and the request that saved it, without calling build;
	//  3. reads the member's account request.AccountID, keeping it from
	//     being disconnected until the transaction ends, or returns
	//     [connectedaccount.ErrNotFound];
	//  4. reads the member's synchronized message request.AnsweredID, when
	//     set, or returns [ErrAnsweredNotFound], and calls build with it, the
	//     account, and the member's attempts after attempt.Since;
	//  5. saves the message build returns as waiting, an attempt at
	//     attempt.At, deleting the member's attempts at or before
	//     attempt.Since, request, and last the job that sends the message, so
	//     no message waits without a job.
	//
	// It returns the message and, when request.Key had saved it before, the
	// request that saved it; nil for a new message. An error from build rolls
	// back and is returned unchanged.
	InsertOutgoingMessage(ctx context.Context, attempt Attempt, request Request, build func(CreateState) (NewMessage, error)) (Message, *Request, error)

	// InsertOutgoingMessageCopy, in one transaction:
	//  1. locks the member attempt.MemberID, returning
	//     [connectedaccount.ErrDeactivated] when they are deactivated;
	//  2. reads the member's message messageID, or returns [ErrNotFound];
	//  3. returns the copy already sent again, when there is one, without
	//     calling build;
	//  4. reads the message's account, keeping it from being disconnected,
	//     or returns [ErrNotFound] when it is gone;
	//  5. calls build with both and the member's attempts after
	//     attempt.Since;
	//  6. saves the copy build returns as waiting, the original's link to
	//     it, an attempt as [Storage.InsertOutgoingMessage] does but no key,
	//     and last the job that sends the copy.
	//
	// It returns the copy, and whether it was made before (step 3). An error
	// from build rolls back and is returned unchanged.
	InsertOutgoingMessageCopy(ctx context.Context, attempt Attempt, messageID uuid.UUID, build func(CopyState) (NewMessage, error)) (Message, bool, error)

	// DismissOutgoingMessage, in one transaction:
	//  1. locks memberID's message messageID, or returns [ErrNotFound];
	//  2. calls dismiss with it;
	//  3. when dismiss returns true, saves the message dismissed at at.
	//
	// It returns the message as saved. An error from dismiss rolls back and
	// is returned unchanged.
	DismissOutgoingMessage(ctx context.Context, memberID memberid.ID, messageID uuid.UUID, at time.Time, dismiss func(Message) (bool, error)) (Message, error)

	// ReadOutgoingMessage returns memberID's message messageID, or
	// [ErrNotFound] when memberID has no such message.
	ReadOutgoingMessage(ctx context.Context, memberID memberid.ID, messageID uuid.UUID) (Message, error)

	// ListOutgoingMessages returns memberID's messages, at most limit: the
	// outstanding ones ([Message.Outstanding]) first, then the rest, each
	// newest first, each with an empty [Content.Body].
	ListOutgoingMessages(ctx context.Context, memberID memberid.ID, limit int) ([]Message, error)

	// ReadOutgoingMessageToSend returns message messageID, or [ErrNotFound]
	// when there is none, e.g. after its account was disconnected.
	ReadOutgoingMessageToSend(ctx context.Context, messageID uuid.UUID) (Message, error)

	// UpdateOutgoingMessage locks message messageID's account, then reads
	// whether its sending member is deactivated and the message, calls
	// update with both, and when update says to save, saves the
	// [Transition] it returns, with its sender's address on the account
	// when it names one, in one transaction. The account comes before the
	// message because a disconnect locks them in that order. It returns the
	// message as saved, or as read when update saved nothing, or
	// [ErrNotFound] when there is no such message. An error from update
	// rolls back and is returned unchanged.
	UpdateOutgoingMessage(ctx context.Context, messageID uuid.UUID, update func(SendState) (next Transition, save bool, err error)) (Message, error)
}

// Sender is the account a message is sent from, as storage reads it.
type Sender struct {
	ConnectedAccountID int64
	Email              string
	// NeedsReconnect is whether Google refused the account's token.
	NeedsReconnect bool
	// Credential is the account's sealed refresh token, only to check that a
	// key still opens it.
	Credential connectedaccount.Credential
}

// NewMessage is a message to save, before it has an ID.
type NewMessage struct {
	// From is the sending account's address.
	From string
	Content
	AmplopMessageID string
	Threading
	// ProviderThreadID is the Gmail thread a reply is sent into, or empty.
	ProviderThreadID string
	// CreatedAt is when the member asked to send it, which dates it.
	CreatedAt time.Time
}

// Answered is the synchronized message a reply answers, as storage reads it.
type Answered struct {
	// ConnectedAccountID is the account that holds the message.
	ConnectedAccountID int64
	// ProviderThreadID is Gmail's ID for its thread in that account.
	ProviderThreadID string
	Subject          string
	// InternetMessageID, InReplyTo, and References are its own threading
	// headers as synchronized, each msg-id with its angle brackets;
	// InternetMessageID is empty when it has none.
	InternetMessageID string
	InReplyTo         []string
	References        []string
}

// Request is what a request to send saves a message under: the sending
// account, the request's idempotency key, and for a reply, the answered
// message. A repeat with the key is the same request only when it names the
// same account and answered message.
type Request struct {
	AccountID int64
	Key       uuid.UUID
	// AnsweredID is the member's synchronized message a reply answers; nil
	// for a new message.
	AnsweredID *uuid.UUID
}

// Attempt is a member's request to send, which the send limit counts.
type Attempt struct {
	MemberID memberid.ID
	// At is when the member asked.
	At time.Time
	// Since is where the limit's longest window starts: earlier attempts no
	// longer count.
	Since time.Time
}

// CreateState is what storage reads, under the member's lock, for a new
// message.
type CreateState struct {
	Sender Sender
	// Attempts are the times of the member's attempts after [Attempt.Since].
	Attempts []time.Time
	// Answered is the message a reply answers; nil for a new message.
	Answered *Answered
}

// CopyState is what storage reads, under the member's lock, for a message
// sent again.
type CopyState struct {
	// Original is the message to send again.
	Original Message
	// Sender is the original's account as it is now.
	Sender Sender
	// Attempts are the times of the member's attempts after [Attempt.Since].
	Attempts []time.Time
}

// Transition is a message's next state, which [Service]'s send steps decide
// and storage saves.
type Transition struct {
	Status Status
	// Failure is set only when [Transition.Status] is [StatusFailed].
	Failure Failure
	// Sent and SentAt are set only when [Transition.Status] is [StatusSent].
	// A Sent without a thread keeps the message's [Message.ProviderThreadID],
	// e.g. the thread a reply was saved for.
	Sent   Sent
	SentAt *time.Time
	// SenderEmail, when not empty, is the sending account's address now,
	// saved on the account.
	SenderEmail string
}

// SendState is a message as storage reads it under its account's lock,
// with its sender's state.
type SendState struct {
	Message
	// SenderDeactivated is whether the sending account's member is
	// deactivated, so no provider work is done for a deactivated member.
	SenderDeactivated bool
}
