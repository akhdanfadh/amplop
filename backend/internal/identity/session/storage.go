package session

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"
	"uuid"

	"amplop/internal/util/memberid"
)

// ErrNotFound means no session, or no sign-in challenge, matches. Ending a
// session by ID also returns it for an expired row or another user's row,
// and reading an identity returns it for a deactivated user.
var ErrNotFound = errors.New("session not found")

// Storage keeps sessions, sign-in challenges and sign-in attempts in the
// database.
type Storage interface {
	// ReadSessionIdentity returns the session with hash, expired or not, and
	// its account with the account's factor and email verification state, all
	// read in one statement, so a session is never paired with an account
	// state saved after the session was ended. A missing session, or a
	// deactivated user's, returns [ErrNotFound].
	ReadSessionIdentity(ctx context.Context, hash [sha256.Size]byte) (IdentityState, error)

	// TouchSession saves lastUsedAt as the last use of the session with hash.
	// A session that is gone is left gone, with no error.
	TouchSession(ctx context.Context, hash [sha256.Size]byte, lastUsedAt time.Time) error

	// StartSignIn locks the owner and reads the current password hash, factor,
	// and whether the owner is deactivated.
	// It saves the chosen session or challenge and deletes expired challenges
	// atomically; saving a session also deletes the user's expired sessions.
	// A missing user returns [account.ErrUserNotFound].
	StartSignIn(ctx context.Context, userID memberid.ID, update func(SignInState) (SignInChange, error)) error

	// DeleteSession succeeds even when the row is already missing.
	DeleteSession(ctx context.Context, hash [sha256.Size]byte) error

	// ReadUserSessions returns every session row the user owns, newest
	// sign-in first, including expired rows that neither a sign-in nor the
	// cleanup has deleted yet.
	ReadUserSessions(ctx context.Context, userID memberid.ID) ([]State, error)

	// DeleteUserSession deletes the user's session with this public ID and
	// returns it, expired or not. Another user's session returns
	// [ErrNotFound], like a missing one.
	DeleteUserSession(ctx context.Context, userID memberid.ID, id uuid.UUID) (State, error)

	// DeleteUserOtherSessions locks the user and, if the session keep still
	// exists, deletes the user's other sessions in one statement and returns
	// them, expired ones included. A missing keep returns [ErrNotFound] and
	// deletes nothing; a missing user returns [account.ErrUserNotFound].
	DeleteUserOtherSessions(ctx context.Context, userID memberid.ID, keep [sha256.Size]byte) ([]State, error)

	// DeleteExpiredSessions deletes up to limit sessions that expiry counts as
	// expired, skipping sessions another transaction holds, and returns how
	// many it deleted.
	DeleteExpiredSessions(ctx context.Context, expiry Expiry, limit int) (int, error)

	// DeleteExpiredChallenges deletes up to limit sign-in challenges that
	// expired at or before expiredBy, skipping challenges another transaction
	// holds, and returns how many it deleted.
	DeleteExpiredChallenges(ctx context.Context, expiredBy time.Time, limit int) (int, error)

	// ReserveAttempt saves an attempt and returns its ID if check accepts the
	// client's attempts created after since. A check error saves nothing.
	// Reservations for one client wait for each other, across every copy of
	// the API, so attempts sent at once cannot pass a limit together.
	ReserveAttempt(ctx context.Context, attempt Attempt, since time.Time, check func([]Attempt) error) (int64, error)

	// DeleteAttempt removes an attempt by ID. A missing ID is harmless.
	DeleteAttempt(ctx context.Context, id int64) error

	// DeleteOldSignInAttempts deletes up to limit attempts created at or
	// before since, skipping attempts another transaction holds, and returns
	// how many it deleted.
	DeleteOldSignInAttempts(ctx context.Context, since time.Time, limit int) (int, error)

	// ChallengeUser returns the user the sign-in challenge with hash belongs
	// to, without granting them anything, or [ErrNotFound].
	ChallengeUser(ctx context.Context, hash [sha256.Size]byte) (memberid.ID, error)

	// CompleteSignIn locks the user, reads the owned challenge and calls update.
	// Completion consumes the challenge and optional backup code, saves the step
	// and session, deletes the user's expired sessions, and removes only the
	// successful attempt in one transaction. It reads whether the owner is
	// deactivated. A missing challenge returns [ErrNotFound], and a missing
	// user [account.ErrUserNotFound].
	CompleteSignIn(ctx context.Context, userID memberid.ID, hash [sha256.Size]byte, update func(CodeSignInState) (CodeSignInChange, error)) error

	// FinishTOTP locks the user, then the session, and loads the factor and
	// the waiting set. A missing session returns [ErrNotFound], and a missing
	// or deactivated user [account.ErrUserNotFound]. On callback success it
	// saves the factor, makes the hashes the active backup codes, deletes the
	// waiting set, and replaces all user sessions with the new session, in
	// the same transaction. Any error rolls back every write.
	FinishTOTP(ctx context.Context, userID memberid.ID, hash [sha256.Size]byte, update func(EnrollmentState) (EnrollmentChange, error)) error
}
