package identitystore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/restorenotice"
	"amplop/internal/infra/postgres"
	"amplop/internal/util/memberid"
)

// SaveRestoreNotices saves, in tx, for every account of a restored database
// the notice the app shows.
func SaveRestoreNotices(ctx context.Context, tx pgx.Tx) error {
	if err := sqlc.New(tx).UpsertRestoreNotices(ctx); err != nil {
		return fmt.Errorf("save restore notices: %w", err)
	}
	return nil
}

// ReadRestoreNotice implements [restorenotice.Storage.ReadRestoreNotice].
func (db *DB) ReadRestoreNotice(ctx context.Context, userID memberid.ID) (*restorenotice.Notice, error) {
	dismissedAt, err := sqlc.New(db.pool).GetRestoreNotice(ctx, userID.Int64())
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read restore notice: %w", err)
	}
	// Never nil here: the transaction that saves a notice also saves the time.
	restoredAt, dataAsOf, err := postgres.LastRestore(ctx, db.pool)
	if err != nil {
		return nil, fmt.Errorf("read the last restore: %w", err)
	}
	return &restorenotice.Notice{RestoredAt: *restoredAt, DataAsOf: dataAsOf, DismissedAt: dismissedAt}, nil
}

// DismissRestoreNotice implements
// [restorenotice.Storage.DismissRestoreNotice].
func (db *DB) DismissRestoreNotice(ctx context.Context, userID memberid.ID, dismissedAt time.Time) error {
	err := sqlc.New(db.pool).DismissRestoreNotice(ctx, sqlc.DismissRestoreNoticeParams{UserID: userID.Int64(), DismissedAt: &dismissedAt})
	if err != nil {
		return fmt.Errorf("dismiss restore notice: %w", err)
	}
	return nil
}
