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
	"amplop/internal/identity/emailverification"
	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/attemptstore"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/memberid"
)

// RequestEmailVerification implements [emailverification.Storage.RequestEmailVerification].
func (db *DB) RequestEmailVerification(ctx context.Context, memberID memberid.ID, now time.Time, create func(emailverification.RequestState) (emailverification.Link, attemptlimit.Span, error)) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the member's row, so the member's requests and redeems take
		// turns: the limits count every link, and no link is saved for an
		// account a redeem verified or a deactivation signed out meanwhile.
		user, err := lockActiveUser(ctx, queries, memberID)
		if err != nil {
			return err
		}

		// 2. Read what create decides from.
		verified, err := queries.ReadUserEmailVerified(ctx, memberID.Int64())
		if err != nil {
			return fmt.Errorf("read email verified: %w", err)
		}
		subject := attemptstore.MemberSubject(memberID)
		linksSent, err := attemptstore.ListBySubject(ctx, tx, attemptstore.VerificationLink, subject, now)
		if err != nil {
			return err
		}
		settings, err := readSystemEmail(ctx, queries)
		if err != nil {
			return err
		}

		link, span, err := create(emailverification.RequestState{
			Email:       user.Email,
			Verified:    verified,
			SystemEmail: settings,
			LinksSent:   linksSent,
		})
		if err != nil {
			return err
		}
		if err := queries.InsertEmailVerificationLink(ctx, sqlc.InsertEmailVerificationLinkParams{
			TokenHash: link.TokenHash[:],
			UserID:    memberID.Int64(),
			Email:     link.Email,
			CreatedAt: link.CreatedAt,
			ExpiresAt: link.ExpiresAt,
		}); err != nil {
			return fmt.Errorf("insert email verification link: %w", err)
		}
		_, err = attemptstore.Insert(ctx, tx, attemptstore.VerificationLink, attemptstore.Attempt{Subject: &subject, Span: span})
		return err
	})
}

const emailVerifiedAction = "email-verified"

// RedeemEmailVerification implements [emailverification.Storage.RedeemEmailVerification].
func (db *DB) RedeemEmailVerification(ctx context.Context, hash [sha256.Size]byte, redeem func(emailverification.RedeemState) (emailverification.RedeemChange, error)) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Find the link's account, without a lock: the account's row is
		// locked before any row the account owns.
		found, err := queries.ReadEmailVerificationLink(ctx, hash[:])
		if errors.Is(err, pgx.ErrNoRows) {
			return emailverification.ErrLinkInvalid
		}
		if err != nil {
			return fmt.Errorf("read email verification link: %w", err)
		}

		// 2. Lock the account's row, as a request and a deactivation do. A
		// deactivation through the API deletes the links; one written in the
		// database leaves them, and they verify nothing while it lasts.
		memberID := memberid.From(found.UserID)
		user, err := lockActiveUser(ctx, queries, memberID)
		if errors.Is(err, account.ErrUserNotFound) {
			return emailverification.ErrLinkInvalid
		}
		if err != nil {
			return err
		}

		// 3. Read the link again under the lock: a deactivation deletes the
		// account's links, and a reactivation may follow before this redeem
		// gets the lock.
		row, err := queries.ReadEmailVerificationLink(ctx, hash[:])
		if errors.Is(err, pgx.ErrNoRows) {
			return emailverification.ErrLinkInvalid
		}
		if err != nil {
			return fmt.Errorf("read email verification link: %w", err)
		}
		verified, err := queries.ReadUserEmailVerified(ctx, memberID.Int64())
		if err != nil {
			return fmt.Errorf("read email verified: %w", err)
		}

		change, err := redeem(emailverification.RedeemState{
			Link: emailverification.Link{
				TokenHash: hash,
				Email:     row.Email,
				CreatedAt: row.CreatedAt,
				ExpiresAt: row.ExpiresAt,
			},
			Email:    user.Email,
			Verified: verified,
		})
		if err != nil {
			return err
		}

		// An email that was already verified saves and records nothing.
		if change.VerifiedAt != nil {
			if err := queries.UpdateUserEmailVerifiedAt(ctx, sqlc.UpdateUserEmailVerifiedAtParams{
				UserID: row.UserID, EmailVerifiedAt: change.VerifiedAt,
			}); err != nil {
				return fmt.Errorf("save email verified time: %w", err)
			}
			// No session is needed to redeem: whoever holds the link acts, so
			// the event names no actor.
			if err := postgres.InsertAuditEvent(ctx, tx, *change.VerifiedAt, emailVerifiedAction, nil, &row.UserID); err != nil {
				return fmt.Errorf("record email verification: %w", err)
			}
		}
		return nil
	})
}

// DeleteExpiredEmailVerificationLinks implements [emailverification.Storage.DeleteExpiredEmailVerificationLinks].
func (db *DB) DeleteExpiredEmailVerificationLinks(ctx context.Context, expiredBy time.Time, limit int) (int, error) {
	deleted, err := sqlc.New(db.pool).DeleteExpiredEmailVerificationLinkBatch(ctx, sqlc.DeleteExpiredEmailVerificationLinkBatchParams{
		ExpiredBy: expiredBy, BatchSize: int32(min(limit, math.MaxInt32)),
	})
	if err != nil {
		return 0, fmt.Errorf("delete expired email verification links: %w", err)
	}
	return int(deleted), nil
}
