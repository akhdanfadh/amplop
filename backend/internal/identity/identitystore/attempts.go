package identitystore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/session"
	"amplop/internal/infra/postgres/attemptstore"
	"amplop/internal/util/memberid"
)

// ReserveAttempt implements [session.Storage.ReserveAttempt].
func (db *DB) ReserveAttempt(ctx context.Context, attempt session.Attempt, check func([]session.Attempt) error) (int64, error) {
	client := attempt.ClientPrefix
	// The client's lock covers the count and the insert, the client's first
	// attempt included.
	lock := func(ctx context.Context, tx pgx.Tx) error {
		return attemptstore.LockClient(ctx, tx, attemptstore.SignIn, client)
	}
	return attemptstore.Reserve(ctx, db.pool, lock, func(ctx context.Context, tx pgx.Tx) (int64, error) {
		rows, err := attemptstore.ListByClient(ctx, tx, attemptstore.SignIn, client, attempt.CreatedAt)
		if err != nil {
			return 0, err
		}
		attempts := make([]session.Attempt, 0, len(rows))
		for _, row := range rows {
			attempts = append(attempts, session.Attempt{Email: row.Subject, ClientPrefix: client, Span: row.Span})
		}

		if err := check(attempts); err != nil {
			return 0, err
		}

		return attemptstore.Insert(ctx, tx, attemptstore.SignIn, attemptstore.Attempt{
			Subject: attempt.Email, Client: &client, Span: attempt.Span,
		})
	})
}

// GiveBackAttempt implements [session.Storage.GiveBackAttempt].
func (db *DB) GiveBackAttempt(ctx context.Context, id int64) error {
	return attemptstore.GiveBack(ctx, db.pool, id)
}

// ReadGuessing implements [session.Storage.ReadGuessing].
func (db *DB) ReadGuessing(ctx context.Context, email string, now time.Time, atMost int32) (session.Guessing, error) {
	clients, err := attemptstore.CountClients(ctx, db.pool, attemptstore.SignIn, email, now, atMost)
	if err != nil {
		return session.Guessing{}, err
	}
	userID, err := sqlc.New(db.pool).ReadUserID(ctx, email)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return session.Guessing{}, fmt.Errorf("read user ID: %w", err)
	}
	return session.Guessing{Clients: clients, UserID: memberid.From(userID)}, nil
}
