package identitystore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/maintenance"
	"amplop/internal/identity/restorenotice"
	"amplop/internal/infra/postgres"
	"amplop/internal/util/memberid"
)

// SaveRestoreNotices saves, in tx, for every account of a restored database
// the notice the app shows, and with jobs the emails that may go now.
func SaveRestoreNotices(ctx context.Context, tx pgx.Tx, jobs Jobs) error {
	if err := sqlc.New(tx).UpsertRestoreNotices(ctx); err != nil {
		return fmt.Errorf("save restore notices: %w", err)
	}
	return enqueueRestoreEmails(ctx, tx, jobs)
}

// enqueueRestoreEmails saves, in tx with jobs, an email about the last restore
// to each active account that has none sent or on its way and need not wait for
// the end of maintenance ([waitsForEnd]). It saves none while system email can't
// send them.
//
// DESIGN: it takes no lock on the state of maintenance. The reason "restore" is
// first set only by the steps after a restore, before amplop serves, and goes
// once, with the end that emails the others itself. So an old answer leaves
// nobody out and invites nobody early.
func enqueueRestoreEmails(ctx context.Context, tx pgx.Tx, jobs Jobs) error {
	queries := sqlc.New(tx)
	saved, err := readSystemEmail(ctx, queries)
	if err != nil {
		return err
	}
	// Each send asks again, a moment later. Asked here too, so the accounts are
	// listed as unsent at once, and not as on their way until the jobs gave up.
	if err := restorenotice.CheckSettings(saved); err != nil {
		return nil //nolint:nilerr // Nothing failed: an administrator sends them once a test passes.
	}

	state, err := readMaintenance(ctx, queries)
	if err != nil {
		return err
	}
	// The whole list is read before the first save: in the steps after a restore
	// both use one connection.
	unsent, err := queries.LockUnsentRestoreEmails(ctx)
	if err != nil {
		return fmt.Errorf("list the accounts to email about the restore: %w", err)
	}
	for _, user := range unsent {
		if waitsForEnd(account.Role(user.Role), state) {
			continue
		}
		if err := queries.StartRestoreEmail(ctx, user.ID); err != nil {
			return fmt.Errorf("mark the email about the restore: %w", err)
		}
		if err := jobs.EnqueueRestoreNotice(ctx, tx, memberid.From(user.ID)); err != nil {
			return fmt.Errorf("save the email about the restore: %w", err)
		}
	}
	return nil
}

// waitsForEnd reports whether the email to an account with role waits for the end
// of the maintenance a restore started: everyone's but an administrator's.
//
// DESIGN: by the reason, not by who is kept out. One started by hand later has
// nothing to do with the restore, so its members stay listed and can be emailed.
func waitsForEnd(role account.Role, state maintenance.State) bool {
	return state.Reason == maintenance.ReasonRestore && role != account.RoleAdmin
}

// EnqueueRestoreEmails implements [restorenotice.Storage.EnqueueRestoreEmails].
func (db *DB) EnqueueRestoreEmails(ctx context.Context) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		return enqueueRestoreEmails(ctx, tx, db.jobs)
	})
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

// ListRestoreEmails implements [restorenotice.Storage.ListRestoreEmails].
func (db *DB) ListRestoreEmails(ctx context.Context) (restorenotice.Emails, error) {
	restoredAt, _, err := postgres.LastRestore(ctx, db.pool)
	if err != nil {
		return restorenotice.Emails{}, fmt.Errorf("read the last restore: %w", err)
	}
	if restoredAt == nil {
		return restorenotice.Emails{}, nil
	}
	queries := sqlc.New(db.pool)
	state, err := readMaintenance(ctx, queries)
	if err != nil {
		return restorenotice.Emails{}, err
	}
	rows, err := queries.ListRestoreEmails(ctx)
	if err != nil {
		return restorenotice.Emails{}, fmt.Errorf("list the emails about the restore: %w", err)
	}

	emails := restorenotice.Emails{RestoredAt: *restoredAt}
	for _, row := range rows {
		switch {
		case row.Waiting:
			emails.Waiting = append(emails.Waiting, row.Email)
		case !waitsForEnd(account.Role(row.Role), state):
			emails.Unsent = append(emails.Unsent, row.Email)
		}
	}
	return emails, nil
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

// ReadRestoreEmail implements [restorenotice.Storage.ReadRestoreEmail].
func (db *DB) ReadRestoreEmail(ctx context.Context, userID memberid.ID) (*restorenotice.Email, error) {
	recipient, err := sqlc.New(db.pool).GetWaitingRestoreEmail(ctx, userID.Int64())
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the recipient of the restore notice: %w", err)
	}
	_, dataAsOf, err := postgres.LastRestore(ctx, db.pool)
	if err != nil {
		return nil, fmt.Errorf("read the last restore: %w", err)
	}
	return &restorenotice.Email{
		To: recipient.Email, Role: account.Role(recipient.Role), PasswordExpired: recipient.PasswordExpired,
		DataAsOf: dataAsOf, RestoreMaintenance: recipient.RestoreMaintenance,
	}, nil
}

// EndRestoreEmail implements [restorenotice.Storage.EndRestoreEmail].
func (db *DB) EndRestoreEmail(ctx context.Context, userID memberid.ID, end restorenotice.EmailEnd) error {
	err := sqlc.New(db.pool).EndRestoreEmail(ctx, sqlc.EndRestoreEmailParams{UserID: userID.Int64(), Email: string(end)})
	if err != nil {
		return fmt.Errorf("record how the email about the restore ended: %w", err)
	}
	return nil
}
