package messagecontent

import (
	"context"
	"errors"
	"io"
	"iter"
	"time"

	"uuid"
)

// Ref names one stored content.
type Ref struct {
	Account int64     // the connected account the content came from
	ID      uuid.UUID // the blob ID PostgreSQL keeps
}

// ErrNotStored means the store holds no content under a [Ref]. A row may
// still name it, e.g. after a lost volume: fetch the content again.
var ErrNotStored = errors.New("messagecontent: not stored")

// ErrDamaged means the store can tell that what it holds under a [Ref] is
// damaged, e.g. cut short by a bad restore. It finds accidents, not
// tampering. An error of the disk itself while reading is not this error.
// Fetch the content again if its source still has it.
var ErrDamaged = errors.New("messagecontent: damaged")

// Store keeps content by [Ref]. It is safe for concurrent use.
//
// DESIGN: PostgreSQL and the store share no transaction, so a caller puts
// content before committing the row that names it, and deletes it after
// the row is gone. A failed write leaves at worst content no row names,
// which a sweep finds through [Store.ListOlder].
//
// DESIGN: Everything stored is a copy of what the provider has, and the code
// relies on it: content that is lost, damaged, or can't be read counts as
// not stored and is fetched again, and a start on an empty store only logs a
// warning ([Service.ContentMissing]). Content that only amplop has, e.g. a
// file a member uploads to send, breaks both. Before a store takes any, a
// start must refuse a store that is not its database's, e.g. an unmounted
// disk or a folder two installs share, and a failed read must be reported.
type Store interface {
	// Put stores content, from its current offset to its end, under ref,
	// replacing any content there, so a retry may repeat it. A store may
	// read content more than once, seeking back to that offset: to send a
	// hash of it ahead of it, so the content arrives whole, and to retry.
	// It returns content's read error, wrapped. After any error ref holds
	// its old content or all of the new, never part of either, e.g. when
	// an upload was stored but its answer lost: call Put again.
	Put(ctx context.Context, ref Ref, content io.ReadSeeker) error

	// Get returns ref's content as a stream, which the caller closes. It
	// returns [ErrNotStored] when the store holds none. It, or a read of
	// the stream, returns [ErrDamaged] when the store can tell that the
	// content is damaged. A store may learn that only at the end, so what a
	// caller has read may be wrong, with no error yet, until the stream
	// gives [io.EOF].
	//
	// ctx may end the stream too, or may not: a caller that must outlast ctx
	// passes one that does not end, and one that must stop with it looks at
	// ctx itself.
	Get(ctx context.Context, ref Ref) (io.ReadCloser, error)

	// Delete removes the content of refs; a ref the store lacks is not an error.
	Delete(ctx context.Context, refs []Ref) error

	// DeleteAccount removes all content of one connected account.
	DeleteAccount(ctx context.Context, account int64) error

	// ListOlder yields every stored content last written before cutoff, of
	// every account, in no set order. A store may keep times to the second
	// only. The listing stops at the first error, which it yields. A store
	// may first delete what its own failed writes left, so a caller lists
	// regularly.
	ListOlder(ctx context.Context, cutoff time.Time) iter.Seq2[Ref, error]
}
