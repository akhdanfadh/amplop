package messagecontent

import (
	"context"
	"fmt"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/provider"
	"amplop/internal/mail/util/providerbudget"
)

// fetchMessage fetches message's content from its provider and saves it,
// whatever its date, mailbox, or earlier failure, as when a member opens
// it. A message whose parts are saved keeps them, and its text is stored
// again under the IDs they name, which restores text the store lost. It
// returns [connectedaccount.ErrNotConfigured] when Gmail is not offered,
// [ErrMessageNotFound], an access error from
// [connectedaccount.Service.Token], a [Provider]'s errors,
// [provider.ErrBusy] when the provider took too long,
// [ErrTooManyParts], or a store's or storage's error.
func (s *Service) fetchMessage(ctx context.Context, message Message) error {
	root, texts, err := s.receiveWithin(ctx, message)
	if err != nil {
		return err
	}
	// With the request's whole time: the budget bounds the provider alone.
	return s.save(ctx, message, root, texts)
}

// receiveWithin returns what [Service.receive] does, taking the access
// token and calling the provider within [providerbudget.Budget].
func (s *Service) receiveWithin(ctx context.Context, message Message) (Part, []Text, error) {
	budget, cancel := providerbudget.Within(ctx)
	defer cancel()

	token, err := s.accounts.Token(budget, message.AccountID)
	if err != nil {
		return Part{}, nil, busy(budget, err)
	}
	root, texts, err := s.receive(budget, token, message)
	return root, texts, busy(budget, s.accounts.AfterRefusal(budget, message.AccountID, err))
}

// busy returns err, from a call made within budget, as wrapping
// [provider.ErrBusy] when the budget running out caused it: the provider
// took too long.
func busy(budget context.Context, err error) error {
	if providerbudget.Exceeded(budget, err) {
		return fmt.Errorf("%w: %w", provider.ErrBusy, err)
	}
	return err
}

// fetch fetches message from its provider with token and saves its parts
// and text.
func (s *Service) fetch(ctx context.Context, token connectedaccount.AccessToken, message Message) error {
	root, texts, err := s.receive(ctx, token, message)
	if err != nil {
		return err
	}
	return s.save(ctx, message, root, texts)
}

// receive returns message's part tree and the content of every text part a
// view may show, from its provider with token.
func (s *Service) receive(ctx context.Context, token connectedaccount.AccessToken, message Message) (Part, []Text, error) {
	received, err := s.provider.Message(ctx, token, message.AccountID, message.ProviderID)
	if err != nil {
		return Part{}, nil, fmt.Errorf("fetch message: %w", err)
	}
	root, texts, err := Parse(received)
	if err != nil {
		return Part{}, nil, err
	}
	// A provider may send a long text part separately, e.g. Gmail by
	// attachmentId; without it, the message would show no text.
	for _, part := range separateTexts(root, texts) {
		content, contentCharset, err := s.provider.PartContent(ctx, token, message.AccountID, message.ProviderID, part.ID)
		if err != nil {
			return Part{}, nil, fmt.Errorf("fetch part %q: %w", part.ID, err)
		}
		texts = append(texts, Text{PartID: part.ID, Content: DecodeFrom(part, contentCharset, content)})
	}
	return root, texts, nil
}

// separateTexts returns the text parts of root that a view may show, as
// [Parse] collects them, that have no [Text] in texts: those whose
// content the provider sends separately.
func separateTexts(root Part, texts []Text) []Part {
	have := make(map[string]bool, len(texts))
	for _, text := range texts {
		have[text.PartID] = true
	}
	var missing []Part
	var walk func(part Part)
	walk = func(part Part) {
		if part.Kind == KindText && !have[part.ID] {
			missing = append(missing, part)
		}
		// Only a multipart's children are shown, as in parse.
		if part.Kind != KindMultipart {
			return
		}
		for _, child := range part.Parts {
			walk(child)
		}
	}
	walk(root)
	return missing
}

// fetchPart fetches the content of part, the part at path of message, from
// its provider, stores it, and returns the part naming it: a text part's
// content converted to UTF-8 as [DecodeFrom] does, any other's as the
// provider gives it. A part stored before is stored again under its ID,
// which restores content the store lost. It returns
// [connectedaccount.ErrNotConfigured] when Gmail is not offered,
// [ErrMessageNotFound], [ErrPartNotFound] when the message's parts went
// meanwhile, an access error, a [Provider]'s errors, or a store's or
// storage's error.
func (s *Service) fetchPart(ctx context.Context, message Message, path []int, part Part) (Part, error) {
	// Within the request's own time, not the provider budget: a large
	// attachment may need more than the budget gives.
	token, err := s.accounts.Token(ctx, message.AccountID)
	if err != nil {
		return Part{}, err
	}
	content, contentCharset, err := s.provider.PartContent(ctx, token, message.AccountID, message.ProviderID, part.ID)
	if err != nil {
		return Part{}, fmt.Errorf("fetch part: %w", s.accounts.AfterRefusal(ctx, message.AccountID, err))
	}
	// A file is kept as received; a provider may have converted a text
	// part's bytes, e.g. Gmail's inline data, which then stays converted.
	if part.Kind == KindText {
		content = DecodeFrom(part, contentCharset, content)
	}
	return s.savePart(ctx, message, path, part, content)
}

// partAt returns the part of root at path, the index of each part on the
// way down, and whether there is one.
func partAt(root Part, path []int) (Part, bool) {
	part := root
	for _, i := range path {
		if i < 0 || i >= len(part.Parts) {
			return Part{}, false
		}
		part = part.Parts[i]
	}
	return part, true
}
