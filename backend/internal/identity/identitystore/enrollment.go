package identitystore

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/session"
	"amplop/internal/util/memberid"
)

// FinishTOTP activates userID's factor, makes its waiting codes the active
// backup codes, and replaces their sessions, in one transaction, with the
// change update returns for the session with hash. It returns
// [session.ErrNotFound] when the session is gone, and
// [account.ErrUserNotFound] when the user is missing or deactivated. An
// error rolls back every write.
func (db *DB) FinishTOTP(ctx context.Context, userID memberid.ID, hash [sha256.Size]byte, update func(session.EnrollmentState) (session.EnrollmentChange, error)) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the member, the lock every two-factor write and every
		// sign-in takes first. A deactivation ended the session this request
		// was checked with.
		if _, err := lockActiveUser(ctx, queries, userID); err != nil {
			return err
		}

		// 2. Lock the session, and read the factor and the waiting set. Ending
		// a session by its ID takes no member lock: it waits for this one and
		// then finds the session gone. Without this lock, it could answer that
		// it ended a session that step 5 then replaces with a new one.
		row, err := queries.LockUserSession(ctx, sqlc.LockUserSessionParams{UserID: userID.Int64(), TokenHash: hash[:]})
		if errors.Is(err, pgx.ErrNoRows) {
			return session.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock finishing session: %w", err)
		}
		factor, err := readTOTP(ctx, queries, userID.Int64())
		if err != nil {
			return err
		}
		waiting, err := readWaiting(ctx, queries, userID.Int64())
		if err != nil {
			return err
		}

		// 3. Let update accept or refuse.
		state, err := sessionState(row)
		if err != nil {
			return err
		}
		next, err := update(session.EnrollmentState{Session: state, Factor: factor, Waiting: waiting})
		if err != nil {
			return err
		}

		// 4. Activate the factor, make the waiting codes active, and delete
		// the waiting set with its display copy.
		if err := saveTOTP(ctx, queries, userID.Int64(), next.Factor); err != nil {
			return fmt.Errorf("activate TOTP factor: %w", err)
		}
		if err := replaceBackupCodes(ctx, queries, userID.Int64(), next.BackupHashes); err != nil {
			return err
		}
		if err := queries.DeleteTOTPWaitingBackupCodes(ctx, userID.Int64()); err != nil {
			return fmt.Errorf("delete finished waiting codes: %w", err)
		}

		// 5. Remove every old session, each proven by the password alone,
		// before inserting the replacement. An unfinished sign-in stays: it
		// completes only with a code of the factor saved above.
		if err := queries.DeleteUserSessions(ctx, userID.Int64()); err != nil {
			return fmt.Errorf("end finishing sessions: %w", err)
		}
		if err := queries.InsertSession(ctx, insertSessionParams(next.Session)); err != nil {
			return fmt.Errorf("save finishing session: %w", err)
		}
		return nil
	})
}
