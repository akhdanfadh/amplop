package identitystore

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/totp"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/infra/postgres/attemptstore"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
)

// ReadTOTPStatus implements [totp.Storage.ReadTOTPStatus].
func (db *DB) ReadTOTPStatus(ctx context.Context, userID memberid.ID) (totp.StatusRecord, error) {
	return readTOTPStatus(ctx, sqlc.New(db.pool), userID)
}

// readTOTPStatus returns what userID's two-factor status is made from.
func readTOTPStatus(ctx context.Context, queries *sqlc.Queries, userID memberid.ID) (totp.StatusRecord, error) {
	row, err := queries.ReadUserTOTPStatus(ctx, userID.Int64())
	if err != nil {
		return totp.StatusRecord{}, fmt.Errorf("read TOTP status: %w", err)
	}

	record := totp.StatusRecord{
		ConfirmedAt: row.ConfirmedAt, StartedAt: row.StartedAt, BackupCodesLeft: int(row.BackupCodesLeft),
		WaitingExpiresAt: row.WaitingExpiresAt, OfferStopped: row.OfferStopped,
	}
	if row.SessionID != nil {
		record.SessionID = *row.SessionID
	}
	return record, nil
}

// StopTOTPOffer implements [totp.Storage.StopTOTPOffer].
func (db *DB) StopTOTPOffer(ctx context.Context, userID memberid.ID, sessionID uuid.UUID, at time.Time) (totp.StatusRecord, error) {
	var record totp.StatusRecord
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the member, as every two-factor write does.
		if _, err := lockActiveUser(ctx, queries, userID); err != nil {
			return err
		}

		// 2. Read that the request's session is still theirs: a recovery or a
		// reset may have ended it while this waited for the lock, and a stop
		// from it must not save the answer again. The session needs no lock:
		// ending it beside the stop gives the same as ending it right after.
		_, err := queries.ReadUserSessionByID(ctx, sqlc.ReadUserSessionByIDParams{UserID: userID.Int64(), ID: sessionID})
		if errors.Is(err, pgx.ErrNoRows) {
			return totp.ErrSessionEnded
		}
		if err != nil {
			return fmt.Errorf("read stopping session: %w", err)
		}

		// 3. Save the time, unless one is saved: a repeat keeps the first.
		stoppedAt, err := queries.ReadUserTOTPOfferStoppedAt(ctx, userID.Int64())
		if err != nil {
			return fmt.Errorf("read stopped TOTP offer: %w", err)
		}
		if stoppedAt == nil {
			if err := queries.UpdateUserTOTPOfferStoppedAt(ctx, sqlc.UpdateUserTOTPOfferStoppedAtParams{UserID: userID.Int64(), StoppedAt: &at}); err != nil {
				return fmt.Errorf("stop TOTP offer: %w", err)
			}
		}

		// 4. Read the status, which the answer shows.
		record, err = readTOTPStatus(ctx, queries, userID)
		return err
	})
	if err != nil {
		return totp.StatusRecord{}, err
	}
	return record, nil
}

// removeTOTP deletes userID's factor, and with it every backup code, and
// clears a stopped offer: without two-factor authentication the account is
// offered it anew.
func removeTOTP(ctx context.Context, queries *sqlc.Queries, userID memberid.ID) error {
	// 1. Clear the offer. Beyond the row the caller locked, a write of users
	// takes a lock on the table, which comes before the rows the member owns
	// (infra/postgres's lock order).
	if err := queries.UpdateUserTOTPOfferStoppedAt(ctx, sqlc.UpdateUserTOTPOfferStoppedAtParams{UserID: userID.Int64()}); err != nil {
		return fmt.Errorf("clear stopped TOTP offer: %w", err)
	}

	// 2. Delete the factor.
	if err := queries.DeleteUserTOTP(ctx, userID.Int64()); err != nil {
		return fmt.Errorf("delete TOTP factor: %w", err)
	}
	return nil
}

// readTOTP returns userID's factor, nil when none.
func readTOTP(ctx context.Context, queries *sqlc.Queries, userID memberid.ID) (*totp.Factor, error) {
	row, err := queries.ReadUserTOTP(ctx, userID.Int64())
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read TOTP: %w", err)
	}
	return &totp.Factor{
		Secret: encryption.SealedFrom(row.KeyID, row.SecretCiphertext), ConfirmedAt: row.ConfirmedAt,
		LastStep: row.LastStep, StartedAt: row.StartedAt, SessionID: row.SessionID,
	}, nil
}

// endUnfinishedTOTP deletes what userID started in two-factor and did not
// finish by now: an enrollment still within its time, and backup codes that
// wait to be saved. A confirmed factor and its active codes stay, and so does
// an expired enrollment, which tells the member that their setup ran out of
// time.
func endUnfinishedTOTP(ctx context.Context, queries *sqlc.Queries, userID memberid.ID, now time.Time) error {
	factor, err := readTOTP(ctx, queries, userID)
	if err != nil {
		return err
	}
	if factor != nil && factor.ConfirmedAt == nil && totp.CheckEnrollment(*factor, now) == nil {
		if err := queries.DeleteUserTOTP(ctx, userID.Int64()); err != nil {
			return fmt.Errorf("delete unfinished TOTP enrollment: %w", err)
		}
	}
	if err := queries.DeleteTOTPWaitingBackupCodes(ctx, userID.Int64()); err != nil {
		return fmt.Errorf("delete waiting backup codes: %w", err)
	}
	return nil
}

// saveTOTP saves userID's factor.
func saveTOTP(ctx context.Context, queries *sqlc.Queries, userID memberid.ID, factor totp.Factor) error {
	return queries.UpsertUserTOTP(ctx, sqlc.UpsertUserTOTPParams{
		UserID: userID.Int64(), KeyID: factor.Secret.KeyID(), SecretCiphertext: factor.Secret.Reveal(),
		ConfirmedAt: factor.ConfirmedAt, LastStep: factor.LastStep, StartedAt: factor.StartedAt,
		SessionID: factor.SessionID,
	})
}

// readWaiting returns userID's waiting backup-code set, nil when none. A set
// without a display copy has the zero [totp.Waiting.Copy].
func readWaiting(ctx context.Context, queries *sqlc.Queries, userID memberid.ID) (*totp.Waiting, error) {
	row, err := queries.ReadTOTPWaitingBackupCodes(ctx, userID.Int64())
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read waiting backup codes: %w", err)
	}
	waiting := &totp.Waiting{Hashes: hashesFrom(row.CodeHashes), ExpiresAt: row.ExpiresAt}
	if row.KeyID != nil {
		waiting.Copy = encryption.SealedFrom(*row.KeyID, row.CodesCiphertext)
	}
	// The column's CHECK holds the saved hash to 32 bytes.
	copy(waiting.TokenHash[:], row.TokenHash)
	return waiting, nil
}

// hashesFrom returns the backup-code hashes a row saved, as their type.
func hashesFrom(saved []string) []passwordhash.Hash {
	hashes := make([]passwordhash.Hash, len(saved))
	for i, hash := range saved {
		hashes[i] = passwordhash.From(hash)
	}
	return hashes
}

// revealHashes returns the texts of hashes, for a row to save.
func revealHashes(hashes []passwordhash.Hash) []string {
	texts := make([]string, len(hashes))
	for i, hash := range hashes {
		texts[i] = hash.Reveal()
	}
	return texts
}

// replaceBackupCodes replaces userID's whole set of active backup codes, so
// no older hash survives.
func replaceBackupCodes(ctx context.Context, queries *sqlc.Queries, userID memberid.ID, hashes []passwordhash.Hash) error {
	if err := queries.DeleteTOTPBackupCodes(ctx, userID.Int64()); err != nil {
		return fmt.Errorf("remove old backup codes: %w", err)
	}
	for _, hash := range hashes {
		if err := queries.InsertTOTPBackupCode(ctx, sqlc.InsertTOTPBackupCodeParams{UserID: userID.Int64(), CodeHash: hash.Reveal()}); err != nil {
			return fmt.Errorf("save backup code: %w", err)
		}
	}
	return nil
}

// saveWaiting saves userID's waiting set, replacing any. A set without a
// display copy saves NULL for its key and ciphertext.
func saveWaiting(ctx context.Context, queries *sqlc.Queries, userID memberid.ID, waiting totp.Waiting) error {
	params := sqlc.UpsertTOTPWaitingBackupCodesParams{
		UserID: userID.Int64(), CodeHashes: revealHashes(waiting.Hashes), TokenHash: waiting.TokenHash[:], ExpiresAt: waiting.ExpiresAt,
	}
	if !waiting.Copy.IsZero() {
		keyID := waiting.Copy.KeyID()
		params.KeyID, params.CodesCiphertext = &keyID, waiting.Copy.Reveal()
	}
	if err := queries.UpsertTOTPWaitingBackupCodes(ctx, params); err != nil {
		return fmt.Errorf("save waiting backup codes: %w", err)
	}
	return nil
}

// UpdateTOTP saves the [totp.Change] update returns for userID's factor and
// waiting set, each nil when absent, in one transaction. It returns
// [account.ErrUserNotFound] when the member is missing or deactivated.
func (db *DB) UpdateTOTP(ctx context.Context, userID memberid.ID, update func(totp.Record) (totp.Change, error)) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the member before reading, so a first enrollment and a
		// restart run one after the other even when there is no factor row to
		// lock yet. A deactivation ended the session this request was checked
		// with.
		if _, err := lockActiveUser(ctx, queries, userID); err != nil {
			return err
		}

		// 2. Read the factor and waiting set, and let update decide.
		factor, err := readTOTP(ctx, queries, userID)
		if err != nil {
			return err
		}
		waiting, err := readWaiting(ctx, queries, userID)
		if err != nil {
			return err
		}
		next, err := update(totp.Record{Factor: factor, Waiting: waiting})
		if err != nil {
			return err
		}

		// 3. Save the factor first: the waiting set references it.
		if next.Factor != nil {
			if err := saveTOTP(ctx, queries, userID, *next.Factor); err != nil {
				return fmt.Errorf("save TOTP: %w", err)
			}
		}
		if next.DeleteWaiting {
			if err := queries.DeleteTOTPWaitingBackupCodes(ctx, userID.Int64()); err != nil {
				return fmt.Errorf("delete waiting backup codes: %w", err)
			}
		}
		if next.Waiting != nil {
			if err := saveWaiting(ctx, queries, userID, *next.Waiting); err != nil {
				return err
			}
		}
		if next.BackupHashes != nil {
			if err := replaceBackupCodes(ctx, queries, userID, next.BackupHashes); err != nil {
				return err
			}
		}

		// Clear the attempts here, so they roll back with the change and nothing
		// fails after codes are revealed.
		if next.ClearAttempts {
			if err := attemptstore.DeleteBySubject(ctx, tx, attemptstore.TOTP, attemptstore.MemberSubject(userID)); err != nil {
				return fmt.Errorf("clear TOTP attempts: %w", err)
			}
		}
		if next.AttemptID != 0 {
			if err := attemptstore.Delete(ctx, tx, next.AttemptID); err != nil {
				return fmt.Errorf("clear TOTP attempt: %w", err)
			}
		}
		return nil
	})
}

// CancelTOTP deletes userID's factor, in one transaction, if check accepts it,
// nil when none, and returns the status record read last in it. It returns
// [account.ErrUserNotFound] when the member is missing or deactivated.
func (db *DB) CancelTOTP(ctx context.Context, userID memberid.ID, check func(*totp.Factor) error) (totp.StatusRecord, error) {
	var record totp.StatusRecord
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the member, the lock every write of the enrollment takes
		// first, its finish included. A deactivation ended the session this
		// request was checked with.
		if _, err := lockActiveUser(ctx, queries, userID); err != nil {
			return err
		}

		// 2. Read the factor and let check accept or refuse.
		current, err := readTOTP(ctx, queries, userID)
		if err != nil {
			return err
		}
		if err := check(current); err != nil {
			return err
		}

		// Cascading deletion removes the waiting set with the factor.
		if err := queries.DeleteUserTOTP(ctx, userID.Int64()); err != nil {
			return fmt.Errorf("cancel TOTP enrollment: %w", err)
		}

		record, err = readTOTPStatus(ctx, queries, userID)
		return err
	})
	if err != nil {
		return totp.StatusRecord{}, err
	}
	return record, nil
}

// DeleteExpiredTOTPWaitingCodes implements
// [totp.Storage.DeleteExpiredTOTPWaitingCodes].
func (db *DB) DeleteExpiredTOTPWaitingCodes(ctx context.Context, expiredBy time.Time, limit int) (int, error) {
	deleted, err := sqlc.New(db.pool).DeleteExpiredTOTPWaitingBackupCodeBatch(ctx, sqlc.DeleteExpiredTOTPWaitingBackupCodeBatchParams{
		ExpiredBy: expiredBy, BatchSize: int32(min(limit, math.MaxInt32)),
	})
	if err != nil {
		return 0, fmt.Errorf("delete expired waiting backup codes: %w", err)
	}
	return int(deleted), nil
}

// ListTOTPFactors implements [totp.Storage.ListTOTPFactors].
func (db *DB) ListTOTPFactors(ctx context.Context) ([]totp.MemberFactor, error) {
	rows, err := sqlc.New(db.pool).ListTOTPFactors(ctx)
	if err != nil {
		return nil, fmt.Errorf("list TOTP factors: %w", err)
	}
	factors := make([]totp.MemberFactor, len(rows))
	for i, row := range rows {
		factors[i] = totp.MemberFactor{UserID: memberid.From(row.UserID), Factor: totp.Factor{
			Secret: encryption.SealedFrom(row.KeyID, row.SecretCiphertext), ConfirmedAt: row.ConfirmedAt,
			LastStep: row.LastStep, StartedAt: row.StartedAt, SessionID: row.SessionID,
		}}
	}
	return factors, nil
}

// ListTOTPWaitingCopies implements [totp.Storage.ListTOTPWaitingCopies].
func (db *DB) ListTOTPWaitingCopies(ctx context.Context, now time.Time) ([]totp.MemberCopy, error) {
	rows, err := sqlc.New(db.pool).ListTOTPWaitingCopies(ctx, now)
	if err != nil {
		return nil, fmt.Errorf("list waiting backup-code copies: %w", err)
	}
	copies := make([]totp.MemberCopy, len(rows))
	for i, row := range rows {
		copies[i] = totp.MemberCopy{UserID: memberid.From(row.UserID), Copy: encryption.SealedFrom(row.KeyID, row.CodesCiphertext)}
	}
	return copies, nil
}
