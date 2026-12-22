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

// Action is what a session check decides for the session's row.
type Action int

// The actions: keep the row as it is, touch its activity time, or delete
// it.
const (
	Keep Action = iota
	Touch
	Delete
)

// Change is the storage action chosen by a session check.
// It permits a last-use update or deletion, never expiry extension.
type Change struct {
	Action     Action
	LastUsedAt time.Time
}

// Storage keeps sessions, sign-in challenges and sign-in attempts in the
// database. Updates serialize decisions for each session.
type Storage interface {
	// ReadSessionIdentity loads account, factor, and email verification state in
	// one snapshot, rechecking the session so enrollment revocation cannot grant
	// old proof access. A missing session, or a deactivated user's, returns
	// [ErrNotFound].
	ReadSessionIdentity(ctx context.Context, hash [sha256.Size]byte) (IdentityState, error)

	// StartSignIn locks the owner and reads the current password hash, factor,
	// and whether the owner is deactivated.
	// It saves the chosen session or challenge and deletes expired challenges
	// atomically; saving a session also deletes the user's expired sessions.
	// A missing user returns [account.ErrUserNotFound].
	StartSignIn(ctx context.Context, userID memberid.ID, update func(SignInState) (SignInChange, error)) error

	// UpdateSession applies a Go decision to a session in one transaction.
	// It locks and loads the row, calls update, then saves its decision.
	// An error rolls back the change.
	// [Keep] performs no write. A missing row returns [ErrNotFound].
	UpdateSession(ctx context.Context, hash [sha256.Size]byte, update func(State) (Change, error)) error

	// DeleteSession succeeds even when the row is already missing.
	DeleteSession(ctx context.Context, hash [sha256.Size]byte) error

	// ReadUserSessions returns every session row the user owns, newest
	// sign-in first, including expired rows the Go rules have not deleted yet.
	ReadUserSessions(ctx context.Context, userID memberid.ID) ([]State, error)

	// UpdateUserSession is [Storage.UpdateSession] for the user's session with
	// this public ID. Another user's session returns [ErrNotFound], like a missing
	// one.
	UpdateUserSession(ctx context.Context, userID memberid.ID, id uuid.UUID, update func(State) (Change, error)) error

	// DeleteUserOtherSessions locks the user, reads the session keep, and
	// calls check with its state. If check accepts it, one statement deletes
	// the user's other sessions, and they are returned, expired ones included.
	// A missing keep returns [ErrNotFound], and a missing user
	// [account.ErrUserNotFound]. An error deletes nothing.
	DeleteUserOtherSessions(ctx context.Context, userID memberid.ID, keep [sha256.Size]byte, check func(State) error) ([]State, error)

	// ReserveAttempt saves an attempt and returns its ID if check accepts it.
	// It removes rows created at or before cutoff, then calls check with the
	// client's remaining rows. A check error saves nothing. Reservations for
	// one client wait for each other, across every copy of the API, so
	// attempts sent at once cannot pass a limit together.
	ReserveAttempt(ctx context.Context, attempt Attempt, cutoff time.Time, check func([]Attempt) error) (int64, error)

	// DeleteAttempt removes an attempt by ID. A missing ID is harmless.
	DeleteAttempt(ctx context.Context, id int64) error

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
