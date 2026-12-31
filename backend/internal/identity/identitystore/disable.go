package identitystore

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/totp"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/infra/postgres/attemptstore"
	"amplop/internal/util/memberid"
)

// DisableTOTP removes userID's factor and backup codes and clears the attempt
// with attemptID, in one transaction, if check accepts the member's factor
// and backup codes. It also starts a stopped offer again, and returns the
// status record read last in that transaction. It returns
// [account.ErrUserNotFound] when the member is missing or deactivated.
func (db *DB) DisableTOTP(ctx context.Context, userID memberid.ID, attemptID int64, check func(totp.DisableState) error) (totp.StatusRecord, error) {
	var record totp.StatusRecord
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the member. A deactivation ended the session this request was
		// checked with.
		if _, err := lockActiveUser(ctx, queries, userID); err != nil {
			return err
		}

		// 2. Read the factor and the backup codes.
		factor, err := readTOTP(ctx, queries, userID)
		if err != nil {
			return err
		}
		rows, err := queries.ReadTOTPBackupCodes(ctx, userID.Int64())
		if err != nil {
			return fmt.Errorf("read turn-off backup codes: %w", err)
		}
		hashes := make([]passwordhash.Hash, 0, len(rows))
		for _, row := range rows {
			hashes = append(hashes, passwordhash.From(row.CodeHash))
		}

		if err := check(totp.DisableState{Factor: factor, BackupHashes: hashes}); err != nil {
			return err
		}

		if err := removeTOTP(ctx, queries, userID); err != nil {
			return fmt.Errorf("remove TOTP factor: %w", err)
		}

		// Clear the attempt, which rolls back with the removal.
		if err := attemptstore.Delete(ctx, tx, attemptID); err != nil {
			return fmt.Errorf("clear TOTP turn-off attempt: %w", err)
		}

		record, err = readTOTPStatus(ctx, queries, userID)
		return err
	})
	if err != nil {
		return totp.StatusRecord{}, err
	}
	return record, nil
}
