// Package identitystore stores the identity area's data in PostgreSQL: it
// implements each identity feature's Storage on one [DB]. Its
// transactions take their locks in the order package [postgres] gives.
package identitystore

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"amplop/internal/util/memberid"
)

// DB stores the identity area's data in PostgreSQL. Each feature adds its
// methods.
type DB struct {
	pool *pgxpool.Pool
	jobs Jobs
}

// New returns a DB on pool that saves background jobs with jobs.
func New(pool *pgxpool.Pool, jobs Jobs) *DB {
	return &DB{pool: pool, jobs: jobs}
}

// Jobs saves the identity area's background jobs in a transaction of
// [DB]'s, so each commits or rolls back with the change that needs it,
// e.g. identityjobs.Client.
type Jobs interface {
	// EnqueuePasswordResetLink saves, in tx, the workflow that sends a reset
	// link to the account with userID, if it may reset; userID is the zero ID
	// when no account has the requested email.
	EnqueuePasswordResetLink(ctx context.Context, tx pgx.Tx, userID memberid.ID) error

	// EnqueuePasswordChangedNotice saves, in tx, the workflow that tells the
	// user with userID that their password changed at changedAt.
	EnqueuePasswordChangedNotice(ctx context.Context, tx pgx.Tx, userID memberid.ID, changedAt time.Time) error

	// EnqueueRecoveryNotice saves, in tx, the workflow that emails every
	// active administrator about the recovery of the one with userID at
	// recoveredAt.
	EnqueueRecoveryNotice(ctx context.Context, tx pgx.Tx, userID memberid.ID, recoveredAt time.Time) error

	// EnqueueSystemEmailChangeNotice saves, in tx, the workflow that emails
	// every active administrator, through the replacement with replacementID,
	// that the user with actorID changed the system email settings at savedAt.
	EnqueueSystemEmailChangeNotice(ctx context.Context, tx pgx.Tx, replacementID int64, actorID memberid.ID, savedAt time.Time) error

	// EnqueueRestoreNotice saves, in tx, the workflow that emails the user with
	// userID about the last restore.
	EnqueueRestoreNotice(ctx context.Context, tx pgx.Tx, userID memberid.ID) error
}
