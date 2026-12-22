// Package mailstore stores the mail area's data in PostgreSQL: it
// implements each mail feature's Storage on one [DB]. Its transactions
// take their locks in the order the database kit gives, in the package
// comment of internal/infra/postgres.
package mailstore

import (
	"context"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"amplop/internal/util/memberid"
)

// DB stores the mail area's data in PostgreSQL. Each feature adds its
// methods.
type DB struct {
	pool *pgxpool.Pool
	jobs Jobs
}

// New returns a DB on pool that saves background jobs with jobs.
func New(pool *pgxpool.Pool, jobs Jobs) *DB {
	return &DB{pool: pool, jobs: jobs}
}

// Jobs saves the mail area's background jobs in a transaction of [DB]'s,
// so each commits or rolls back with the change that needs it, e.g.
// mailjobs.Client.
type Jobs interface {
	// EnqueueAccountRemoval saves, in tx, the workflow that finishes the
	// account removal removalID: it revokes the kept refresh token at Google.
	EnqueueAccountRemoval(ctx context.Context, tx pgx.Tx, removalID int64) error

	// EnqueueSync saves, in tx, the workflow that synchronizes account
	// accountID's mail with its provider, a full sync for a new account.
	// It reports false, saving nothing and leaving tx usable, when the
	// account's sync is already queued or running.
	EnqueueSync(ctx context.Context, tx pgx.Tx, accountID int64) (bool, error)

	// EnqueueOutgoingMessage saves, in tx, the workflow that sends the
	// outgoing message messageID.
	EnqueueOutgoingMessage(ctx context.Context, tx pgx.Tx, messageID uuid.UUID) error

	// EnqueueContentDeletion saves, in tx, the workflow that deletes account
	// accountID's blobs with blobIDs from the content store.
	EnqueueContentDeletion(ctx context.Context, tx pgx.Tx, accountID int64, blobIDs []uuid.UUID) error

	// EnqueueAccountContentDeletion saves, in tx, the workflow that deletes all
	// of disconnected account accountID's content from the content store.
	EnqueueAccountContentDeletion(ctx context.Context, tx pgx.Tx, accountID int64) error

	// EnqueueSearchIndexing saves, in tx, the workflow that makes member
	// owner's messages with ids in the search index what PostgreSQL holds
	// when it runs.
	EnqueueSearchIndexing(ctx context.Context, tx pgx.Tx, owner memberid.ID, ids []uuid.UUID) error

	// EnqueueSearchAccountRemoval saves, in tx, the workflow that removes
	// member owner's disconnected account accountID from the search index.
	EnqueueSearchAccountRemoval(ctx context.Context, tx pgx.Tx, owner memberid.ID, accountID int64) error
}
