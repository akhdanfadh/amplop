package identitystore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/memberid"
)

// ReadCredentials loads an account and its hash by its exact email, as
// emailaddress.Parse returns it.
// Missing accounts return [account.ErrUserNotFound].
func (db *DB) ReadCredentials(ctx context.Context, email string) (account.Credentials, error) {
	row, err := sqlc.New(db.pool).ReadUserCredentials(ctx, email)
	if errors.Is(err, pgx.ErrNoRows) {
		return account.Credentials{}, account.ErrUserNotFound
	}
	if err != nil {
		return account.Credentials{}, fmt.Errorf("read user credentials: %w", err)
	}
	return account.Credentials{
		User: account.User{ID: memberid.From(row.ID), Email: row.Email, Role: account.Role(row.Role)}, PasswordHash: passwordhash.From(row.PasswordHash),
	}, nil
}

// lockedUser is a member's account as [lockUser] reads it under the lock,
// with when it was deactivated, nil while active.
type lockedUser struct {
	account.User
	DeactivatedAt *time.Time
}

// lockUser locks the row of the member with userID through queries, which
// must be the caller's transaction's: a row lock holds only until that
// transaction ends. It returns the account as it is under the lock, or
// [account.ErrUserNotFound] when there is none.
func lockUser(ctx context.Context, queries *sqlc.Queries, userID memberid.ID) (lockedUser, error) {
	row, err := queries.LockUser(ctx, userID.Int64())
	if errors.Is(err, pgx.ErrNoRows) {
		return lockedUser{}, account.ErrUserNotFound
	}
	if err != nil {
		return lockedUser{}, fmt.Errorf("lock user: %w", err)
	}
	return lockedUser{
		User:          account.User{ID: memberid.From(row.ID), Email: row.Email, Role: account.Role(row.Role)},
		DeactivatedAt: row.DeactivatedAt,
	}, nil
}

// lockActiveUser locks the row of the member with userID as [lockUser]
// does, and returns [account.ErrUserNotFound] for a deactivated account
// too.
func lockActiveUser(ctx context.Context, queries *sqlc.Queries, userID memberid.ID) (account.User, error) {
	locked, err := lockUser(ctx, queries, userID)
	if err != nil {
		return account.User{}, err
	}
	// A deactivated member is signed out, so what a member does for their
	// own account finds none.
	if locked.DeactivatedAt != nil {
		return account.User{}, account.ErrUserNotFound
	}
	return locked.User, nil
}
