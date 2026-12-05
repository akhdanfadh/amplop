// Package postgres stores amplop's data in PostgreSQL.
package postgres

import (
	"context"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DB stores amplop's data in PostgreSQL. Each feature adds its methods.
type DB struct {
	pool      *pgxpool.Pool
	workflows Workflows
}

// New returns a DB on pool that saves background work with workflows.
func New(pool *pgxpool.Pool, workflows Workflows) *DB {
	return &DB{pool: pool, workflows: workflows}
}

// Workflows saves background work in a transaction of [DB]'s, so it commits
// or rolls back with the change that needs it, e.g. internal/dbos's Client.
// It embeds one interface per feature that saves a job.
type Workflows interface {
	RecoveryWorkflows
	PasswordResetWorkflows
	ConnectedAccountWorkflows
	OutgoingMessageWorkflows
	SyncWorkflows
	MessageContentWorkflows
	SearchWorkflows
}

// SearchWorkflows saves the jobs of the search index.
type SearchWorkflows interface {
	// EnqueueSearchIndexing saves, in tx, the workflow that makes member
	// owner's messages with ids in the search index what PostgreSQL holds
	// when it runs.
	EnqueueSearchIndexing(ctx context.Context, tx pgx.Tx, owner int64, ids []uuid.UUID) error
	// EnqueueSearchAccountRemoval saves, in tx, the workflow that removes
	// member owner's disconnected account accountID from the search index.
	EnqueueSearchAccountRemoval(ctx context.Context, tx pgx.Tx, owner, accountID int64) error
}

// MessageContentWorkflows saves the jobs of message content.
type MessageContentWorkflows interface {
	// EnqueueContentDeletion saves, in tx, the workflow that deletes account
	// accountID's blobs with blobIDs from the content store.
	EnqueueContentDeletion(ctx context.Context, tx pgx.Tx, accountID int64, blobIDs []uuid.UUID) error
	// EnqueueAccountContentDeletion saves, in tx, the workflow that deletes all
	// of disconnected account accountID's content from the content store.
	EnqueueAccountContentDeletion(ctx context.Context, tx pgx.Tx, accountID int64) error
}

// OutgoingMessageWorkflows saves the jobs of outgoing messages.
type OutgoingMessageWorkflows interface {
	// EnqueueOutgoingMessage saves, in tx, the workflow that sends the
	// outgoing message messageID.
	EnqueueOutgoingMessage(ctx context.Context, tx pgx.Tx, messageID uuid.UUID) error
}

// SyncWorkflows saves the jobs of mail synchronization.
type SyncWorkflows interface {
	// EnqueueSync saves, in tx, the workflow that synchronizes account
	// accountID's mail with its provider, a full sync for a new account.
	// It reports false, saving nothing and leaving tx usable, when the
	// account's sync is already queued or running.
	EnqueueSync(ctx context.Context, tx pgx.Tx, accountID int64) (bool, error)
}

// ConnectedAccountWorkflows saves the jobs of connected accounts.
type ConnectedAccountWorkflows interface {
	// EnqueueAccountRemoval saves, in tx, the workflow that finishes the
	// account removal removalID: it revokes the kept refresh token at Google.
	EnqueueAccountRemoval(ctx context.Context, tx pgx.Tx, removalID int64) error
}

// PasswordResetWorkflows saves the jobs of password reset.
type PasswordResetWorkflows interface {
	// EnqueuePasswordResetLink saves, in tx, the workflow that sends a reset
	// link for the request with attemptID to the account with userID, if it
	// may reset; userID is 0 when no account has the requested email.
	EnqueuePasswordResetLink(ctx context.Context, tx pgx.Tx, attemptID, userID int64) error

	// EnqueuePasswordChangedNotice saves, in tx, the workflow that tells the
	// user with userID that their password changed at changedAt.
	EnqueuePasswordChangedNotice(ctx context.Context, tx pgx.Tx, userID int64, changedAt time.Time) error
}

// RecoveryWorkflows saves the jobs of administrator recovery.
type RecoveryWorkflows interface {
	// EnqueueRecoveryNotice saves, in tx, the workflow that emails every
	// active administrator about the recovery of the one with userID at
	// recoveredAt.
	EnqueueRecoveryNotice(ctx context.Context, tx pgx.Tx, userID int64, recoveredAt time.Time) error
}
