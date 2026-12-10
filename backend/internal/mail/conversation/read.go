package conversation

import (
	"context"
	"slices"
	"time"
	"uuid"

	"amplop/internal/util/memberid"
)

// List returns one page of userID's conversations as query asks, with
// the errors of [Storage.ListConversations] and [ErrInvalidLimit].
func (s *Service) List(ctx context.Context, userID memberid.ID, query Query) ([]Conversation, error) {
	if query.Limit < 1 || query.Limit > MaxLimit {
		return nil, ErrInvalidLimit
	}
	return s.storage.ListConversations(ctx, userID, query)
}

// CountAfter returns how many of userID's conversations in place, of
// account or [EveryAccount], are newer than after, e.g. the newest one a
// list shows, with the errors of [Storage.ListConversations].
func (s *Service) CountAfter(ctx context.Context, userID memberid.ID, place Place, account int64, after time.Time) (int, error) {
	return s.storage.CountConversationsAfter(ctx, userID, place, account, after)
}

// Places returns the unread count of every place of userID's accounts,
// each label with its parent, in [Storage.ListPlaceCounts] order.
func (s *Service) Places(ctx context.Context, userID memberid.ID) ([]PlaceCount, error) {
	return s.storage.ListPlaceCounts(ctx, userID)
}

// Get returns userID's conversation id with its messages but drafts,
// oldest first, each linked to the message it answers ([Message.Answers]),
// and where its provider's web app shows it, or [ErrNotFound].
func (s *Service) Get(ctx context.Context, userID memberid.ID, id uuid.UUID) (Detail, error) {
	detail, err := s.storage.ReadConversation(ctx, userID, id)
	if err != nil {
		return Detail{}, err
	}
	// A draft shows nowhere: amplop cannot open one.
	detail.Messages = slices.DeleteFunc(detail.Messages, Message.draft)
	linkAnswers(detail.Messages)
	detail.ProviderURL = s.provider.ConversationURL(detail.Source, detail.Conversation)
	return detail, nil
}

// linkAnswers sets each of messages' [Message.Answers]: the message among
// messages whose Message-ID is the last of its In-Reply-To. In-Reply-To
// lists the parents a message answers (RFC 5322 section 3.6.4); taking
// the last as the one answered is amplop's choice, as a reply names one
// parent and a mailer adding more puts the newest last. Of two copies
// with one Message-ID, e.g. a message the account sent itself, it
// answers the first in messages' order.
func linkAnswers(messages []Message) {
	byMessageID := make(map[string]uuid.UUID, len(messages))
	for _, m := range messages {
		if _, seen := byMessageID[m.MessageID]; m.MessageID != "" && !seen {
			byMessageID[m.MessageID] = m.ID
		}
	}
	for i, m := range messages {
		if len(m.InReplyTo) == 0 {
			continue
		}
		if answered, ok := byMessageID[m.InReplyTo[len(m.InReplyTo)-1]]; ok && answered != m.ID {
			messages[i].Answers = answered
		}
	}
}
