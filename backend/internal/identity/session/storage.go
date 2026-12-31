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
	// its account with whether its email is verified, and whether and why
	// amplop is under maintenance, all read in one statement, so a session is
	// never paired with an account state saved after the session was ended. A
	// missing session, a deactivated user's, or one whose password has expired,
	// returns [ErrNotFound].
	ReadSessionIdentity(ctx context.Context, hash [sha256.Size]byte) (IdentityState, error)

	// TouchSession saves lastUsedAt as the last use of the session with hash.
	// A session that is gone is left gone, with no error.
	TouchSession(ctx context.Context, hash [sha256.Size]byte, lastUsedAt time.Time) error

	// StartSignIn locks the owner and reads the current password hash, role,
	// factor, whether the owner is deactivated, and whether the password has
	// expired, and reads without a lock whether amplop is under maintenance.
	// It saves the chosen session or challenge and deletes expired challenges
	// atomically. Before it saves a session, it deletes the one
	// [SignInChange.Replaced] names, whoever owns it, the user's expired
	// sessions, and as many of the other live ones, used longest ago first, as
	// it takes to keep the new one within [MaxSessions], so the new one never
	// goes; it returns how many live ones that ended, the replaced one not
	// among them. A missing user returns [account.ErrUserNotFound].
	StartSignIn(ctx context.Context, userID memberid.ID, update func(SignInState) (SignInChange, error)) (int, error)

	// ReadRefusalFacts returns whether amplop is under maintenance, and whether
	// the password of an account that is not deactivated expired after since,
	// both read in one statement without a lock.
	ReadRefusalFacts(ctx context.Context, since time.Time) (RefusalFacts, error)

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

	// ReserveAttempt saves attempt and returns its ID if check accepts the
	// client's attempts that still count when attempt was made. A check error
	// is returned unchanged and saves nothing, and an attempt whose commit
	// got no answer, e.g. because the request ended, is given back.
	// Reservations for one client wait for each other, across every copy of
	// the API, so attempts sent at once cannot pass a limit together.
	ReserveAttempt(ctx context.Context, attempt Attempt, check func([]Attempt) error) (int64, error)

	// GiveBackAttempt deletes the attempt with id, which was no failure, also
	// when ctx has ended. A missing ID is harmless.
	GiveBackAttempt(ctx context.Context, id int64) error

	// ReadGuessing returns how many clients have an attempt at email that
	// still counts at now, one whose password is still being checked
	// included, and the account with email. It reads at most atMost of the
	// attempts, so the number can be too low when more count. It does the
	// same reads whether or not there is an account.
	ReadGuessing(ctx context.Context, email string, now time.Time, atMost int32) (Guessing, error)

	// ChallengeUser returns the user the sign-in challenge with hash belongs
	// to, without granting them anything, or [ErrNotFound].
	ChallengeUser(ctx context.Context, hash [sha256.Size]byte) (memberid.ID, error)

	// CompleteSignIn locks the user, reads the owned challenge and whether the
	// owner is deactivated, and calls update. In the same transaction it saves
	// the outcome update returns: a counted failure, a deleted challenge, or a
	// completed sign-in. Completion consumes the challenge and optional backup
	// code, saves the step, removes only the successful attempt, and then
	// makes room for the session and saves it, as [Storage.StartSignIn] does,
	// ending [CodeSignInChange.Replaced] with it, with the same count
	// returned. The attempt goes first, because an ended session takes its
	// connect states along, which come later in the lock order. A missing
	// challenge returns [ErrNotFound], and a missing user
	// [account.ErrUserNotFound].
	CompleteSignIn(ctx context.Context, userID memberid.ID, hash [sha256.Size]byte, update func(CodeSignInState) (CodeSignInChange, error)) (int, error)

	// FinishTOTP locks the user, then the session, and loads the factor and
	// the waiting set. A missing session returns [ErrNotFound], and a missing
	// or deactivated user [account.ErrUserNotFound]. On callback success it
	// saves the factor, makes the hashes the active backup codes, deletes the
	// waiting set, and replaces all user sessions with the new session, in
	// the same transaction. Any error rolls back every write.
	FinishTOTP(ctx context.Context, userID memberid.ID, hash [sha256.Size]byte, update func(EnrollmentState) (EnrollmentChange, error)) error
}
