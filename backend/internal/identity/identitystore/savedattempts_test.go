package identitystore

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/passwordreset"
	"amplop/internal/identity/registration"
	"amplop/internal/identity/session"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/memberid"
)

// This file alone names where a limit's attempts are saved and what the
// store takes to count them, so the tests say what is counted and stay as
// they are when that changes.

// Each limit's longest window, as its feature sets it: an attempt that old
// no longer counts.
const (
	signInWindow       = 15 * time.Minute
	codeWindow         = 24 * time.Hour
	registrationWindow = 24 * time.Hour
	resetRequestWindow = 15 * time.Minute
	resetLinkWindow    = 24 * time.Hour
)

// Counts of attempts: those of the account with ID $1, and setup's.
const (
	countAccountSignIns = "SELECT count(*) FROM attempts WHERE limit_name='sign-in' AND subject=(SELECT email FROM users WHERE id=$1)"
	countAccountCodes   = "SELECT count(*) FROM attempts WHERE limit_name='totp' AND subject=$1::bigint::text"
	countSetups         = "SELECT count(*) FROM attempts WHERE limit_name='sign-in' AND subject IS NULL"
)

// Attempts as JSON, for a snapshot of the account with ID $1: its wrong
// codes, and its failed sign-ins with setup's.
const (
	accountCodesJSON          = "(SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM attempts t WHERE limit_name = 'totp' AND subject = $1::bigint::text)"
	accountAndSetupSignInJSON = "(SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM attempts t WHERE limit_name='sign-in' AND (subject=(SELECT email FROM users WHERE id=$1) OR subject IS NULL))"
)

// saveSignInAttempt saves a failed sign-in for email, nil at setup, from
// client at at.
func saveSignInAttempt(t *testing.T, conn *pgx.Conn, email *string, client string, at time.Time) {
	t.Helper()
	_, err := conn.Exec(t.Context(), "INSERT INTO attempts (limit_name, subject, client, created_at, expires_at) VALUES ('sign-in', $1, $2, $3, $4)", email, client, at, at.Add(signInWindow))
	require.NoError(t, err)
}

// reserveSignIn reserves a setup attempt from client at now, if check
// accepts the times of the client's attempts that still count.
func reserveSignIn(t *testing.T, db *DB, client string, now time.Time, check func(earlier []time.Time) error) error {
	t.Helper()
	attempt := session.Attempt{ClientPrefix: client, Span: attemptlimit.Span{CreatedAt: now, ExpiresAt: now.Add(signInWindow)}}
	_, err := db.ReserveAttempt(t.Context(), attempt, func(attempts []session.Attempt) error {
		var earlier []time.Time
		for _, attempt := range attempts {
			earlier = append(earlier, attempt.CreatedAt)
		}
		return check(earlier)
	})
	return err
}

// countSignIns returns how many failed sign-ins are saved, setup's
// included.
func countSignIns(t *testing.T, conn *pgx.Conn) int {
	t.Helper()
	return rowCount(t, conn, "SELECT count(*) FROM attempts WHERE limit_name = 'sign-in'")
}

// lockAttempt locks the attempt with ID $1, as a statement that changes it
// would.
const lockAttempt = "SELECT 1 FROM attempts WHERE id = $1 FOR UPDATE"

// lockAccountSignIns locks the failed sign-ins of the account with ID $1.
const lockAccountSignIns = "SELECT 1 FROM attempts WHERE limit_name = 'sign-in' AND subject = (SELECT email FROM users WHERE id = $1) FOR UPDATE"

// lockAccountCodes locks the wrong codes of the account with ID $1.
const lockAccountCodes = "SELECT 1 FROM attempts WHERE limit_name = 'totp' AND subject = $1::bigint::text FOR UPDATE"

// saveCodeAttempt saves a wrong code of user at at and returns its ID.
func saveCodeAttempt(t *testing.T, conn *pgx.Conn, user int64, at time.Time) int64 {
	t.Helper()
	var id int64
	err := conn.QueryRow(t.Context(), "INSERT INTO attempts (limit_name, subject, created_at, expires_at) VALUES ('totp', $1::bigint::text, $2, $3) RETURNING id", user, at, at.Add(codeWindow)).Scan(&id)
	require.NoError(t, err)
	return id
}

// reserveCode reserves a code attempt of user at now, if check accepts the
// times of their attempts that still count.
func reserveCode(t *testing.T, db *DB, user int64, now time.Time, check func(earlier []time.Time) error) error {
	t.Helper()
	_, err := db.ReserveTOTPAttempt(t.Context(), memberid.From(user), attemptlimit.Span{CreatedAt: now, ExpiresAt: now.Add(codeWindow)}, check)
	return err
}

// saveRegistrationAttempt saves a registration request from client at at.
func saveRegistrationAttempt(t *testing.T, conn *pgx.Conn, client string, at time.Time) {
	t.Helper()
	_, err := conn.Exec(t.Context(), "INSERT INTO attempts (limit_name, subject, client, created_at, expires_at) VALUES ('registration', 'a@example.org', $1, $2, $3)", client, at, at.Add(registrationWindow))
	require.NoError(t, err)
}

// registrationAttemptClients returns the client prefix of every saved
// registration attempt.
func registrationAttemptClients(t *testing.T, conn *pgx.Conn) []string {
	t.Helper()
	return queryStrings[string](t, conn, "SELECT client FROM attempts WHERE limit_name = 'registration'")
}

// requestRegistration saves a registration request from client at now that
// counts toward no email, and returns the clients whose requests it counted.
func requestRegistration(t *testing.T, db *DB, client string, now time.Time) []string {
	t.Helper()
	var seen []string
	err := db.RequestRegistration(t.Context(), "b@example.org", now, func(state registration.RequestState) (registration.RequestChange, error) {
		for _, attempt := range state.Attempts {
			seen = append(seen, attempt.ClientPrefix)
		}
		return registration.RequestChange{Attempt: registration.Attempt{
			ClientPrefix: client, Span: attemptlimit.Span{CreatedAt: now, ExpiresAt: now.Add(time.Hour)},
		}, Outcome: registration.OutcomeSkipped}, nil
	})
	require.NoError(t, err)
	return seen
}

// saveResetRequest saves a request for a reset link from client at at.
func saveResetRequest(t *testing.T, conn *pgx.Conn, client string, at time.Time) {
	t.Helper()
	_, err := conn.Exec(t.Context(), "INSERT INTO attempts (limit_name, client, created_at, expires_at) VALUES ('reset-request', $1, $2, $3)", client, at, at.Add(resetRequestWindow))
	require.NoError(t, err)
}

// saveResetLink counts a reset link for user at at.
func saveResetLink(t *testing.T, conn *pgx.Conn, user int64, at time.Time) {
	t.Helper()
	_, err := conn.Exec(t.Context(), "INSERT INTO attempts (limit_name, subject, created_at, expires_at) VALUES ('reset-link', $1::bigint::text, $2, $3)", user, at, at.Add(resetLinkWindow))
	require.NoError(t, err)
}

// resetRequestClients returns the client prefix of every saved request for
// a reset link, in order.
func resetRequestClients(t *testing.T, conn *pgx.Conn) []string {
	t.Helper()
	return queryStrings[string](t, conn, "SELECT client FROM attempts WHERE limit_name = 'reset-request' ORDER BY 1")
}

// requestReset records a request for a reset link from client at now, if
// check accepts the times of the client's requests that still count.
func requestReset(t *testing.T, db *DB, client string, now time.Time, check func(earlier []time.Time) error) error {
	t.Helper()
	return db.RecordPasswordResetRequest(t.Context(), client, "kate@example.org", now, func(earlier []time.Time) (attemptlimit.Span, error) {
		return attemptlimit.Span{CreatedAt: now, ExpiresAt: now.Add(resetRequestWindow)}, check(earlier)
	})
}

// createResetLink saves a reset link for user at now, if check accepts the
// times of their links that still count.
func createResetLink(t *testing.T, db *DB, user int64, now time.Time, check func(earlier []time.Time) error) error {
	t.Helper()
	return db.CreatePasswordResetLink(t.Context(), memberid.From(user), now, func(state passwordreset.LinkState) (passwordreset.Link, attemptlimit.Span, error) {
		link := passwordreset.Link{Email: state.Email, CreatedAt: now, ExpiresAt: now.Add(passwordreset.LinkLifetime)}
		return link, attemptlimit.Span{CreatedAt: now, ExpiresAt: now.Add(resetLinkWindow)}, check(state.LinksSent)
	})
}
