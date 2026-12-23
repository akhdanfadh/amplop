package identitystore

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/passwordreset"
	"amplop/internal/infra/postgres"
	"amplop/internal/util/memberid"
)

const passwordResetAction = "password-reset"

// ReadPasswordReset implements [passwordreset.Storage.ReadPasswordReset].
func (db *DB) ReadPasswordReset(ctx context.Context, hash [sha256.Size]byte) (passwordreset.CompleteState, error) {
	return readPasswordReset(ctx, sqlc.New(db.pool), hash)
}

// CompletePasswordReset implements [passwordreset.Storage.CompletePasswordReset].
func (db *DB) CompletePasswordReset(ctx context.Context, hash [sha256.Size]byte, complete func(passwordreset.CompleteState) (passwordreset.CompleteChange, error)) (account.User, error) {
	var user account.User
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Find the link's user, without a lock: the account's row is
		// locked before any row the account owns.
		state, err := readPasswordReset(ctx, queries, hash)
		if err != nil {
			return err
		}

		// 2. Lock the user's row. Completions, link steps, deactivations,
		// sign-ins and two-factor writes for the user take turns here.
		if _, err := lockUser(ctx, queries, state.User.ID); err != nil {
			return err
		}

		// 3. Read again under the lock: another completion or a deactivation
		// may have deleted the link, or deactivated the user, while this
		// waited.
		state, err = readPasswordReset(ctx, queries, hash)
		if err != nil {
			return err
		}

		// 4. Let complete accept or refuse.
		change, err := complete(state)
		if err != nil {
			return err
		}
		user = state.User
		userID := user.ID.Int64()

		// 5. Replace the password, and delete the sessions, the unfinished
		// sign-ins, a two-factor setup still in progress, and backup codes that
		// wait to be saved. A confirmed factor stays: a reset must not get
		// around it (OWASP ASVS 5.0, 6.4.3).
		if err := queries.UpdateUserPassword(ctx, sqlc.UpdateUserPasswordParams{UserID: userID, PasswordHash: change.PasswordHash.Reveal()}); err != nil {
			return fmt.Errorf("replace reset password: %w", err)
		}
		if err := endSignIns(ctx, queries, user.ID, user.Email); err != nil {
			return err
		}
		if err := endUnfinishedTOTP(ctx, queries, user.ID, change.ChangedAt); err != nil {
			return err
		}
		if _, err := queries.DeleteUserPasswordResetLinks(ctx, userID); err != nil {
			return fmt.Errorf("delete password reset links: %w", err)
		}

		// 6. Record the event. No session is needed to complete: whoever
		// holds the link acts, so the event names no actor.
		if err := postgres.InsertAuditEvent(ctx, tx, change.ChangedAt, passwordResetAction, nil, &userID); err != nil {
			return fmt.Errorf("record password reset: %w", err)
		}

		// 7. Save the notice to the owner in this transaction, so it commits
		// or rolls back with the reset.
		if err := db.jobs.EnqueuePasswordChangedNotice(ctx, tx, user.ID, change.ChangedAt); err != nil {
			return fmt.Errorf("save password changed notice: %w", err)
		}
		return nil
	})
	if err != nil {
		return account.User{}, err
	}
	return user, nil
}

// ReadPasswordChangedNotice implements [passwordreset.Storage.ReadPasswordChangedNotice].
func (db *DB) ReadPasswordChangedNotice(ctx context.Context, userID memberid.ID) (passwordreset.NoticeState, error) {
	row, err := sqlc.New(db.pool).ReadPasswordChangedNotice(ctx, userID.Int64())
	if errors.Is(err, pgx.ErrNoRows) {
		return passwordreset.NoticeState{}, account.ErrUserNotFound
	}
	if err != nil {
		return passwordreset.NoticeState{}, fmt.Errorf("read password changed notice: %w", err)
	}
	return passwordreset.NoticeState{Email: row.Email, Active: row.Active}, nil
}

// readPasswordReset returns the state of the link with hash, read through
// queries, or [passwordreset.ErrLinkInvalid] when no link has hash.
func readPasswordReset(ctx context.Context, queries *sqlc.Queries, hash [sha256.Size]byte) (passwordreset.CompleteState, error) {
	row, err := queries.ReadPasswordResetLink(ctx, hash[:])
	if errors.Is(err, pgx.ErrNoRows) {
		return passwordreset.CompleteState{}, passwordreset.ErrLinkInvalid
	}
	if err != nil {
		return passwordreset.CompleteState{}, fmt.Errorf("read password reset link: %w", err)
	}
	return passwordreset.CompleteState{
		Link:        passwordreset.Link{TokenHash: hash, Email: row.Email, CreatedAt: row.CreatedAt.UTC(), ExpiresAt: row.ExpiresAt.UTC()},
		User:        account.User{ID: memberid.From(row.UserID), Email: row.UserEmail, Role: account.Role(row.Role)},
		Deactivated: row.Deactivated,
	}, nil
}

// RecordPasswordResetRequest implements [passwordreset.Storage.RecordPasswordResetRequest].
func (db *DB) RecordPasswordResetRequest(ctx context.Context, client, email string, since time.Time, check func([]time.Time) (time.Time, error)) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the client. The lock covers the count and the insert, so
		// the client limit counts every request, even the client's first.
		if err := queries.LockPasswordResetClient(ctx, client); err != nil {
			return fmt.Errorf("lock password reset client: %w", err)
		}

		// 2. Read the client's attempts within the window.
		times, err := queries.ListPasswordResetClientAttempts(ctx, sqlc.ListPasswordResetClientAttemptsParams{ClientPrefix: &client, Since: since})
		if err != nil {
			return fmt.Errorf("read password reset attempts: %w", err)
		}
		for i := range times {
			times[i] = times[i].UTC()
		}

		// 3. Let check accept or refuse.
		createdAt, err := check(times)
		if err != nil {
			return err
		}

		// 4. Record the attempt.
		attemptID, err := queries.InsertPasswordResetAttempt(ctx, sqlc.InsertPasswordResetAttemptParams{ClientPrefix: &client, CreatedAt: createdAt})
		if err != nil {
			return fmt.Errorf("insert password reset attempt: %w", err)
		}

		// 5. Find the account's ID, 0 for none, and save the job in this
		// transaction, so it commits or rolls back with the attempt. Every
		// request does both, so the answer takes the same work either way.
		userID, err := queries.ReadPasswordResetUserID(ctx, email)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read password reset account: %w", err)
		}
		if err := db.jobs.EnqueuePasswordResetLink(ctx, tx, attemptID, memberid.From(userID)); err != nil {
			return fmt.Errorf("save password reset link job: %w", err)
		}
		return nil
	})
}

// CreatePasswordResetLink implements [passwordreset.Storage.CreatePasswordResetLink].
func (db *DB) CreatePasswordResetLink(ctx context.Context, attemptID int64, userID memberid.ID, since time.Time, create func(passwordreset.LinkState) (passwordreset.Link, error)) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the account's row, so the account's link steps take turns
		// and the limits count every link, and no link is saved for an
		// account a deactivation signed out meanwhile.
		user, err := lockActiveUser(ctx, queries, userID)
		if err != nil {
			return err
		}

		// 2. Read what create decides from.
		id := userID.Int64()
		verified, err := queries.ReadUserEmailVerified(ctx, id)
		if err != nil {
			return fmt.Errorf("read email verified: %w", err)
		}
		linksSent, err := queries.ListPasswordResetUserAttempts(ctx, sqlc.ListPasswordResetUserAttemptsParams{UserID: &id, Since: &since})
		if err != nil {
			return fmt.Errorf("read password reset links sent: %w", err)
		}
		for i := range linksSent {
			linksSent[i] = linksSent[i].UTC()
		}

		// 3. Let create accept or refuse, and save its link for the locked
		// account.
		link, err := create(passwordreset.LinkState{Email: user.Email, Verified: verified, LinksSent: linksSent})
		if err != nil {
			return err
		}
		if err := queries.InsertPasswordResetLink(ctx, sqlc.InsertPasswordResetLinkParams{
			TokenHash: link.TokenHash[:], UserID: id, Email: link.Email,
			CreatedAt: link.CreatedAt, ExpiresAt: link.ExpiresAt,
		}); err != nil {
			return fmt.Errorf("insert password reset link: %w", err)
		}

		// 4. Count the link for the account: mark the request's attempt with
		// the account and the link's time, or, for a later link for it or an
		// attempt the cleanup deleted, save a row of its own, so every link
		// counts. The account limits count that time, which can be well
		// after the request's when this waited for the lock.
		marked, err := queries.MarkPasswordResetAttemptLink(ctx, sqlc.MarkPasswordResetAttemptLinkParams{
			ID: attemptID, UserID: &id, LinkedAt: &link.CreatedAt,
		})
		if err != nil {
			return fmt.Errorf("mark password reset attempt: %w", err)
		}
		if marked == 0 {
			if err := queries.InsertPasswordResetLinkAttempt(ctx, sqlc.InsertPasswordResetLinkAttemptParams{
				UserID: &id, LinkedAt: &link.CreatedAt,
			}); err != nil {
				return fmt.Errorf("count password reset link: %w", err)
			}
		}
		return nil
	})
}

// DeleteExpiredPasswordResetLinks implements [passwordreset.Storage.DeleteExpiredPasswordResetLinks].
func (db *DB) DeleteExpiredPasswordResetLinks(ctx context.Context, expiredBy time.Time, limit int) (int, error) {
	deleted, err := sqlc.New(db.pool).DeleteExpiredPasswordResetLinkBatch(ctx, sqlc.DeleteExpiredPasswordResetLinkBatchParams{
		ExpiredBy: expiredBy, BatchSize: int32(min(limit, math.MaxInt32)),
	})
	if err != nil {
		return 0, fmt.Errorf("delete expired password reset links: %w", err)
	}
	return int(deleted), nil
}

// DeleteOldPasswordResetAttempts implements [passwordreset.Storage.DeleteOldPasswordResetAttempts].
func (db *DB) DeleteOldPasswordResetAttempts(ctx context.Context, since time.Time, limit int) (int, error) {
	deleted, err := sqlc.New(db.pool).DeleteOldPasswordResetAttemptBatch(ctx, sqlc.DeleteOldPasswordResetAttemptBatchParams{
		Since: since, BatchSize: int32(min(limit, math.MaxInt32)),
	})
	if err != nil {
		return 0, fmt.Errorf("delete old password reset attempts: %w", err)
	}
	return int(deleted), nil
}
