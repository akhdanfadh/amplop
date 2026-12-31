package identitystore

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/session"
	"amplop/internal/infra/postgres/attemptstore"
	"amplop/internal/util/memberid"
)

// insertSessionParams returns the row that saves state for userID, with an
// empty User-Agent or invalid address as NULL. Storage assigns the public
// ID, so state.ID is ignored.
func insertSessionParams(userID memberid.ID, state session.State) sqlc.InsertSessionParams {
	params := sqlc.InsertSessionParams{
		TokenHash: state.TokenHash[:], UserID: userID.Int64(),
		CreatedAt: state.CreatedAt, LastUsedAt: state.LastUsedAt, ExpiresAt: state.ExpiresAt,
	}
	if agent := state.Device.UserAgent; agent != "" {
		params.UserAgent = &agent
	}
	if addr := state.Device.Addr; addr.IsValid() {
		params.SignedInFrom = &addr
	}
	return params
}

// sessionState reads a stored row the way the session rules expect it. It
// takes the table's own row type, which sqlc gives a query only when it
// names every column, so the queries name user_id too, which this ignores.
func sessionState(row sqlc.TransientSession) (session.State, error) {
	if len(row.TokenHash) != sha256.Size {
		return session.State{}, errors.New("invalid stored session hash")
	}
	state := session.State{
		TokenHash: [sha256.Size]byte(row.TokenHash), ID: row.ID,
		CreatedAt: row.CreatedAt, LastUsedAt: row.LastUsedAt, ExpiresAt: row.ExpiresAt,
	}
	if row.UserAgent != nil {
		state.Device.UserAgent = *row.UserAgent
	}
	if row.SignedInFrom != nil {
		state.Device.Addr = *row.SignedInFrom
	}
	return state, nil
}

// DeleteUserSession implements [session.Storage.DeleteUserSession].
func (db *DB) DeleteUserSession(ctx context.Context, userID memberid.ID, id uuid.UUID) (session.State, error) {
	row, err := sqlc.New(db.pool).DeleteUserSessionByID(ctx, sqlc.DeleteUserSessionByIDParams{UserID: userID.Int64(), ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return session.State{}, session.ErrNotFound
	}
	if err != nil {
		return session.State{}, fmt.Errorf("delete user session: %w", err)
	}
	return sessionState(row)
}

// TouchSession implements [session.Storage.TouchSession].
func (db *DB) TouchSession(ctx context.Context, hash [sha256.Size]byte, lastUsedAt time.Time) error {
	if err := sqlc.New(db.pool).TouchSession(ctx, sqlc.TouchSessionParams{TokenHash: hash[:], LastUsedAt: lastUsedAt}); err != nil {
		return fmt.Errorf("touch session: %w", err)
	}
	return nil
}

// DeleteSession ends a session; deleting an absent row is harmless.
func (db *DB) DeleteSession(ctx context.Context, hash [sha256.Size]byte) error {
	if err := sqlc.New(db.pool).DeleteSession(ctx, hash[:]); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// ReadUserSessions returns the user's rows; the session rules decide which are live.
func (db *DB) ReadUserSessions(ctx context.Context, userID memberid.ID) ([]session.State, error) {
	rows, err := sqlc.New(db.pool).ReadUserSessions(ctx, userID.Int64())
	if err != nil {
		return nil, fmt.Errorf("read user sessions: %w", err)
	}
	return sessionStates(rows)
}

// DeleteUserOtherSessions implements [session.Storage.DeleteUserOtherSessions].
func (db *DB) DeleteUserOtherSessions(ctx context.Context, userID memberid.ID, keep [sha256.Size]byte) ([]session.State, error) {
	var deleted []session.State
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the member. Two requests that each end the other's
		// sessions, or one beside a finished enrollment, delete rows the
		// other holds: this lock makes the second wait for the first.
		if _, err := lockUser(ctx, queries, userID); err != nil {
			return err
		}

		// 2. Read the kept session: one that was ended meanwhile ends no
		// other. Unlike [DB.FinishTOTP], which replaces its session, this
		// takes no lock on it: the kept session stays, so ending it by its ID
		// beside this gives the same as ending it right after.
		_, err := queries.ReadUserSession(ctx, sqlc.ReadUserSessionParams{UserID: userID.Int64(), TokenHash: keep[:]})
		if errors.Is(err, pgx.ErrNoRows) {
			return session.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("read kept session: %w", err)
		}

		// 3. Delete the other sessions in one statement.
		rows, err := queries.DeleteUserOtherSessions(ctx, sqlc.DeleteUserOtherSessionsParams{UserID: userID.Int64(), Keep: keep[:]})
		if err != nil {
			return fmt.Errorf("delete other sessions: %w", err)
		}
		deleted, err = sessionStates(rows)
		return err
	})
	if err != nil {
		return nil, err
	}
	return deleted, nil
}

// DeleteExpiredSessions implements [session.Storage.DeleteExpiredSessions].
func (db *DB) DeleteExpiredSessions(ctx context.Context, expiry session.Expiry, limit int) (int, error) {
	deleted, err := sqlc.New(db.pool).DeleteExpiredSessionBatch(ctx, sqlc.DeleteExpiredSessionBatchParams{
		ExpiresBy: expiry.ExpiresBy, LastUsedBy: expiry.LastUsedBy, BatchSize: int32(min(limit, math.MaxInt32)),
	})
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions: %w", err)
	}
	return int(deleted), nil
}

// DeleteExpiredChallenges implements [session.Storage.DeleteExpiredChallenges].
func (db *DB) DeleteExpiredChallenges(ctx context.Context, expiredBy time.Time, limit int) (int, error) {
	deleted, err := sqlc.New(db.pool).DeleteExpiredSignInChallengeBatch(ctx, sqlc.DeleteExpiredSignInChallengeBatchParams{
		ExpiredBy: expiredBy, BatchSize: int32(min(limit, math.MaxInt32)),
	})
	if err != nil {
		return 0, fmt.Errorf("delete expired sign-in challenges: %w", err)
	}
	return int(deleted), nil
}

// saveSignInSession saves state as userID's new session, through queries,
// the caller's transaction, which holds the user's lock. It ends the session
// with the hash replaced, whoever owns it, and deletes the user's sessions
// that expiry counts as expired and as many of the live ones, used longest
// ago first, as it takes to keep the new one within [session.MaxSessions].
// It returns how many live ones that ended, the replaced one not counted.
func saveSignInSession(ctx context.Context, queries *sqlc.Queries, userID memberid.ID, state session.State, expiry session.Expiry, replaced [sha256.Size]byte) (int, error) {
	// 1. Make room before the insert, so the new session is never the one to
	// go, whatever the clocks of two copies of the API say. The replaced
	// session is not among those kept, so a member at the cap who signs in
	// over their own session ends no other.
	ended, err := queries.DeleteUserSurplusSessions(ctx, sqlc.DeleteUserSurplusSessionsParams{
		UserID: userID.Int64(), ExpiresBy: expiry.ExpiresBy, LastUsedBy: expiry.LastUsedBy, Keep: session.MaxSessions - 1,
		Replaced: replaced[:],
	})
	if err != nil {
		return 0, fmt.Errorf("delete surplus sessions: %w", err)
	}

	// 2. Save the new one.
	if err := queries.InsertSession(ctx, insertSessionParams(userID, state)); err != nil {
		return 0, fmt.Errorf("save session: %w", err)
	}
	return int(ended), nil
}

func sessionStates(rows []sqlc.TransientSession) ([]session.State, error) {
	states := make([]session.State, 0, len(rows))
	for _, row := range rows {
		state, err := sessionState(row)
		if err != nil {
			return nil, err
		}
		states = append(states, state)
	}
	return states, nil
}

// ReadSessionIdentity implements [session.Storage.ReadSessionIdentity].
func (db *DB) ReadSessionIdentity(ctx context.Context, hash [sha256.Size]byte) (session.IdentityState, error) {
	row, err := sqlc.New(db.pool).ReadSessionIdentity(ctx, hash[:])
	if errors.Is(err, pgx.ErrNoRows) {
		return session.IdentityState{}, session.ErrNotFound
	}
	if err != nil {
		return session.IdentityState{}, fmt.Errorf("read session identity: %w", err)
	}
	saved, err := sessionState(sqlc.TransientSession{
		TokenHash: row.TokenHash, CreatedAt: row.CreatedAt, LastUsedAt: row.LastUsedAt,
		ExpiresAt: row.ExpiresAt, UserAgent: row.UserAgent, SignedInFrom: row.SignedInFrom, ID: row.ID,
	})
	if err != nil {
		return session.IdentityState{}, err
	}
	return session.IdentityState{
		Session:       saved,
		User:          account.User{ID: memberid.From(row.UserID), Email: row.Email, Role: account.Role(row.Role)},
		EmailVerified: row.EmailVerified,

		Maintenance: maintenanceState(row.UnderMaintenance, row.MaintenanceReason),
	}, nil
}

// endSessions ends every way the member with userID is signed in or
// signing in, through queries, the caller's transaction: their unfinished
// sign-ins and their sessions. It keeps the failed sign-in attempts counted
// against their email; [endSignIns] clears those too.
//
// The caller deletes the member's other rows first: the sessions take their
// connect states along, which come after a member's own rows in the lock
// order (internal/infra/postgres).
func endSessions(ctx context.Context, queries *sqlc.Queries, userID memberid.ID) error {
	if _, err := queries.DeleteUserSignInChallenges(ctx, userID.Int64()); err != nil {
		return fmt.Errorf("end sign-in challenges: %w", err)
	}
	// Last, for the connect states that go with them.
	if err := queries.DeleteUserSessions(ctx, userID.Int64()); err != nil {
		return fmt.Errorf("end sessions: %w", err)
	}
	return nil
}

// endSignIns forgets the failed sign-in attempts counted against email, the
// member's address as emailaddress.Parse returns it, and ends their
// unfinished sign-ins and sessions, as [endSessions] does. The caller deletes
// the member's other rows first, as endSessions says.
func endSignIns(ctx context.Context, tx pgx.Tx, userID memberid.ID, email string) error {
	// 1. The password those attempts guessed at is replaced, so they no
	// longer count. Saved emails and throttle keys share emailaddress.Parse's
	// form. They go before the sessions, as every other row of the member.
	if err := attemptstore.DeleteBySubject(ctx, tx, attemptstore.SignIn, email); err != nil {
		return err
	}

	// 2. End the sessions.
	return endSessions(ctx, sqlc.New(tx), userID)
}
