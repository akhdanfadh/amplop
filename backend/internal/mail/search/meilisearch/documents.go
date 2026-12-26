package meilisearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"time"
	"uuid"

	meili "github.com/meilisearch/meilisearch-go"

	"amplop/internal/mail/search"
	"amplop/internal/util/memberid"
)

// document is a [search.Document] as Meilisearch stores it.
//
// DESIGN: user and account IDs are decimal strings, not numbers.
// Meilisearch keeps a number as a 64-bit float, which cannot tell apart
// IDs above 2^53, e.g. 2^53 and 2^53 + 1, so a filter on one would match
// the other. A string matches exactly.
type document struct {
	ID                 string `json:"id"`
	OwnerUserID        string `json:"owner_user_id"`
	ConnectedAccountID string `json:"connected_account_id"`
	// Unix milliseconds, which filters and ranks as a number: Gmail's own
	// precision, so a range or the newest of a conversation is exact.
	// They stay exact, as a 64-bit float holds every integer up to 2^53,
	// some 285,000 years of them.
	InternalDate  int64    `json:"internal_date"`
	Subject       string   `json:"subject"`
	From          string   `json:"from"`
	To            []string `json:"to"`
	CC            []string `json:"cc"`
	BodyText      string   `json:"body_text"`
	AltText       string   `json:"alt_text"`
	FromAddresses []string `json:"from_addresses"`
	HasAttachment bool     `json:"has_attachment"`
	MailboxIDs    []string `json:"mailbox_ids"`
	Conversation  string   `json:"conversation"`
	// The conversation's places, [search.Document.ConversationMailboxIDs]
	// and [search.Document.ConversationFlagged].
	ConversationMailboxIDs []string `json:"conversation_mailbox_ids"`
	ConversationFlagged    bool     `json:"conversation_flagged"`
}

// maxBatchBytes is the most bytes of documents one request carries. A larger
// document goes alone.
//
// DESIGN: bytes, not messages: Meilisearch limits a request's bytes, 100 MB by
// default ("Payload limit size" in
// https://www.meilisearch.com/docs/resources/self_hosting/configuration/reference),
// and messages differ in size a hundredfold. Smaller batches take longer,
// several times so with little memory. They do not lower the most memory
// Meilisearch uses, which is while it fills an empty index, and save a little
// when it replaces documents. Larger ones cost amplop more, which holds a
// batch whole.
const maxBatchBytes = 20_000_000

// errIndexReplaced is an index that was removed while documents were written
// to it, and maybe made again, e.g. by a new, empty Meilisearch.
var errIndexReplaced = errors.New("the Meilisearch index was replaced while it was written")

// Upsert adds documents to owner's index, replacing whole any with the same
// ID, in batches of at most maxBatchBytes, or of one larger document, each
// applied before the next is sent. It returns [search.ErrNoOwner] before
// reading documents, the first error documents yields, and errIndexReplaced.
func (i *Index) Upsert(ctx context.Context, owner memberid.ID, documents iter.Seq2[search.Document, error]) error {
	if err := search.ValidateOwner(owner); err != nil {
		return err
	}
	w := batchWriter{index: i, uid: i.uid(owner)}
	for d, err := range documents {
		if err != nil {
			return err
		}
		if err := w.add(ctx, documentOf(owner, d)); err != nil {
			return err
		}
	}
	return w.finish(ctx)
}

// documentOf returns d, of owner, as Meilisearch stores it.
func documentOf(owner memberid.ID, d search.Document) document {
	return document{
		ID:                     d.ID.String(),
		OwnerUserID:            decimal(owner.Int64()),
		ConnectedAccountID:     decimal(d.ConnectedAccountID),
		InternalDate:           d.InternalDate.UnixMilli(),
		Subject:                d.Subject,
		From:                   d.From,
		To:                     d.To,
		CC:                     d.CC,
		BodyText:               d.BodyText,
		AltText:                d.AltText,
		FromAddresses:          nonNil(d.FromAddresses),
		HasAttachment:          d.HasAttachment,
		MailboxIDs:             texts(d.MailboxIDs),
		Conversation:           conversation(d.ConnectedAccountID, d.ThreadID),
		ConversationMailboxIDs: texts(d.ConversationMailboxIDs),
		ConversationFlagged:    d.ConversationFlagged,
	}
}

// batchWriter writes documents to the index uid, one batch at a time.
type batchWriter struct {
	index   *Index
	uid     string
	batch   bytes.Buffer // the documents not sent yet, a line of JSON each
	sent    int          // how many batches Meilisearch has applied
	created time.Time    // when the index was created, read once a second batch is due
}

// add puts d in the batch, sending what the batch holds first when d would
// take it past the index's limit.
func (w *batchWriter) add(ctx context.Context, d document) error {
	line, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("encode a search document: %w", err)
	}
	if w.batch.Len() > 0 && w.batch.Len()+len(line)+1 > w.index.maxBatchBytes {
		if err := w.send(ctx); err != nil {
			return err
		}
		if w.sent == 1 {
			// d makes a second batch. Read the time now, before amplop reads more
			// mail, so an index replaced meanwhile shows.
			w.created, err = w.indexCreated(ctx)
			if err != nil {
				return err
			}
		}
	}
	w.batch.Write(line)
	w.batch.WriteByte('\n')
	return nil
}

// finish sends the last batch, and checks that all of them went to one index.
// It sends nothing for no documents, not even the settings, which would create
// the index.
func (w *batchWriter) finish(ctx context.Context) error {
	if w.batch.Len() > 0 {
		if err := w.send(ctx); err != nil {
			return err
		}
	}
	if w.sent < 2 {
		return nil
	}
	return w.checkSameIndex(ctx)
}

// send adds the batch to the index, the first one after the settings, and
// waits until Meilisearch has applied it.
func (w *batchWriter) send(ctx context.Context) error {
	if w.sent == 0 {
		// 1. Apply the settings before the first documents, in every upsert. A
		// missing index, e.g. at a member's first write, is created with them,
		// so no search ever meets its documents in an index without them, which
		// refuses the filters every search uses. No delete of the whole index
		// falls between the steps: a rebuild's, the only one, runs in the
		// member's partition of the search queue, as their writes do. As every
		// upsert sends its own worker's settings, an old release's worker still
		// running would undo a new one's.
		//
		// Waiting for them also waits for a batch Meilisearch took from an
		// earlier try that gave up on it, since it works through an index's
		// tasks in order. So it does not merge that batch with this one (step 3).
		task, err := w.index.apply(ctx, w.uid)
		if err := w.index.wait(ctx, "apply search settings", task, err); err != nil {
			return err
		}
	} else if err := w.checkSameIndex(ctx); err != nil {
		// Between batches amplop reads mail, long enough for an operator to put
		// a new, empty Meilisearch in place. This batch would then create the
		// index without the settings and without the batches before it.
		return err
	}

	// 2. Add the documents. Meilisearch would guess the primary key only
	// from a document with exactly one field ending in "id", and these have
	// three. Adding replaces a document; updating would merge into it and keep
	// a mailbox the message left.
	key := fieldID
	task, err := w.index.client.Index(w.uid).AddDocumentsNdjson(ctx, w.batch.Bytes(), &meili.DocumentOptions{PrimaryKey: &key})

	// 3. Wait before the next batch is sent. Meilisearch merges the batches it
	// finds waiting into one, which takes more memory than each alone.
	if err := w.index.wait(ctx, "upsert search documents", task, err); err != nil {
		return err
	}
	w.batch.Reset()
	w.sent++
	return nil
}

// checkSameIndex returns [errIndexReplaced] unless the index is still the one
// the first batch went to.
func (w *batchWriter) checkSameIndex(ctx context.Context) error {
	created, err := w.indexCreated(ctx)
	if err != nil {
		return err
	}
	if !created.Equal(w.created) {
		return fmt.Errorf("upsert search documents: %w", errIndexReplaced)
	}
	return nil
}

// indexCreated returns when Meilisearch created the index, or
// [errIndexReplaced] when there is none.
func (w *batchWriter) indexCreated(ctx context.Context) (time.Time, error) {
	info, err := w.index.client.Index(w.uid).FetchInfo(ctx)
	if err == nil {
		return info.CreatedAt, nil
	}
	err = describe(ctx, "read a search index", err)
	if errors.Is(err, errIndexMissing) {
		return time.Time{}, fmt.Errorf("upsert search documents: %w", errIndexReplaced)
	}
	return time.Time{}, err
}

// conversation returns the conversation key of a message in account's
// thread: the account's ID, a slash, and the thread ID. No two
// conversations share one, as an account's ID holds no slash.
func conversation(account int64, thread string) string {
	return decimal(account) + "/" + thread
}

// nonNil returns values, or an empty list for none, so a document holds
// a list, not null.
func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

// texts returns ids as Meilisearch stores them: canonical text, which a
// filter matches exactly. It returns an empty list for none, not null.
func texts(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for n, id := range ids {
		out[n] = id.String()
	}
	return out
}

// Delete removes owner's documents with these message IDs and waits until
// Meilisearch has applied it. It returns [search.ErrNoOwner] before
// deleting.
func (i *Index) Delete(ctx context.Context, owner memberid.ID, ids []uuid.UUID) error {
	if err := search.ValidateOwner(owner); err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	// All in one request: an ID takes 39 bytes of it, so even a million stay
	// under Meilisearch's limit of a request, which [maxBatchBytes] names.
	keys := make([]string, len(ids))
	for n, id := range ids {
		keys[n] = id.String()
	}
	task, err := i.client.Index(i.uid(owner)).DeleteDocuments(ctx, keys, nil)
	return ignoreMissing(i.wait(ctx, "delete search documents", task, err))
}

// DeleteAccount removes every document of owner's connected account and
// waits until Meilisearch has applied it. It returns [search.ErrNoOwner]
// before deleting.
func (i *Index) DeleteAccount(ctx context.Context, owner memberid.ID, accountID int64) error {
	if err := search.ValidateOwner(owner); err != nil {
		return err
	}
	// The owner, as in every search, in case a document reached the wrong
	// index.
	filter := []string{
		fieldOwner + " = " + quote(decimal(owner.Int64())),
		fieldAccount + " = " + quote(decimal(accountID)),
	}
	task, err := i.client.Index(i.uid(owner)).DeleteDocumentsByFilter(ctx, filter, nil)
	return ignoreMissing(i.wait(ctx, "delete an account's search documents", task, err))
}
