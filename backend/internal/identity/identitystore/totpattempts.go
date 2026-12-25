package identitystore

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/infra/postgres/attemptstore"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/memberid"
)

// ReserveTOTPAttempt implements [totp.Storage.ReserveTOTPAttempt].
func (db *DB) ReserveTOTPAttempt(ctx context.Context, userID memberid.ID, span attemptlimit.Span, check func(earlier []time.Time) error) (int64, error) {
	// The member's row is the lock over the count and the insert. A
	// deactivated member still reserves an attempt, so the code step reaches
	// CompleteSignIn, which deletes their challenge, if it is still in time,
	// and says the account is deactivated.
	lock := func(ctx context.Context, tx pgx.Tx) error {
		_, err := lockUser(ctx, sqlc.New(tx), userID)
		return err
	}
	subject := attemptstore.MemberSubject(userID)
	return attemptstore.Reserve(ctx, db.pool, lock, func(ctx context.Context, tx pgx.Tx) (int64, error) {
		earlier, err := attemptstore.ListBySubject(ctx, tx, attemptstore.TOTP, subject, span.CreatedAt)
		if err != nil {
			return 0, err
		}

		if err := check(earlier); err != nil {
			return 0, err
		}

		return attemptstore.Insert(ctx, tx, attemptstore.TOTP, attemptstore.Attempt{Subject: &subject, Span: span})
	})
}

// GiveBackTOTPAttempt implements [totp.Storage.GiveBackTOTPAttempt].
func (db *DB) GiveBackTOTPAttempt(ctx context.Context, id int64) error {
	return attemptstore.GiveBack(ctx, db.pool, id)
}
