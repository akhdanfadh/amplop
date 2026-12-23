package identitystore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/util/memberid"
)

// ReserveTOTPAttempt saves a code attempt userID makes at the time at, in one
// transaction, if check accepts the times of their attempts made after
// cutoff, and returns its ID. It returns [account.ErrUserNotFound] when the
// user does not exist. An error from check is returned unchanged and saves
// nothing. Code verification happens after this transaction ends.
func (db *DB) ReserveTOTPAttempt(ctx context.Context, userID memberid.ID, at, cutoff time.Time, check func(earlier []time.Time) error) (int64, error) {
	var id int64
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the user. The lock covers the count and the insert. A
		// deactivated owner still reserves an attempt, so the code step
		// reaches CompleteSignIn, which deletes their challenge, if it is still
		// in time, and says the account is deactivated.
		if _, err := queries.LockTOTPUser(ctx, userID.Int64()); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return account.ErrUserNotFound
			}
			return fmt.Errorf("lock TOTP attempt owner: %w", err)
		}

		// 2. Delete attempts older than the window, then read the rest.
		if err := queries.DeleteOldTOTPAttempts(ctx, sqlc.DeleteOldTOTPAttemptsParams{UserID: userID.Int64(), Cutoff: cutoff}); err != nil {
			return fmt.Errorf("delete old TOTP attempts: %w", err)
		}
		earlier, err := queries.ListTOTPAttempts(ctx, userID.Int64())
		if err != nil {
			return fmt.Errorf("read TOTP attempts: %w", err)
		}

		// 3. Let check accept or refuse.
		if err := check(earlier); err != nil {
			return err
		}

		// 4. Save the attempt.
		id, err = queries.InsertTOTPAttempt(ctx, sqlc.InsertTOTPAttemptParams{UserID: userID.Int64(), CreatedAt: at})
		if err != nil {
			return fmt.Errorf("reserve TOTP attempt: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// DeleteTOTPAttempt removes one reservation by ID, after success or on
// release; absence is harmless.
func (db *DB) DeleteTOTPAttempt(ctx context.Context, id int64) error {
	if err := sqlc.New(db.pool).DeleteTOTPAttempt(ctx, id); err != nil {
		return fmt.Errorf("delete TOTP attempt: %w", err)
	}
	return nil
}
