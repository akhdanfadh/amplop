package apitests

import (
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// This file alone names where a limit's attempts are saved, the locks they
// are counted under, and the schedules that delete them, so the tests say
// what is counted and stay as they are when that place changes.

// attemptsTable is the table that holds the attempts, for a test that names a
// table itself.
const attemptsTable = "transient.attempts"

// attemptCleanup is the schedule that deletes attempts once no limit counts
// them.
const attemptCleanup = "amplop.cleanup.attempts"

// Statements a test runs in a transaction of its own to hold the lock a
// limit's count waits for.
const (
	// lockRegistrationAttempts takes the lock every registration request
	// shares.
	lockRegistrationAttempts = "SELECT pg_advisory_xact_lock(hashtextextended('amplop.attempts:registration', 0))"
	// lockResetClient takes the lock that keeps the requests for a reset
	// link of the client $1 one after another.
	lockResetClient = "SELECT pg_advisory_xact_lock(hashtextextended('amplop.attempts:reset-request:' || $1::text, 0))"
	// lockTestMessages takes the lock every test message of system email
	// shares.
	lockTestMessages = "SELECT pg_advisory_xact_lock(hashtextextended('amplop.attempts:test-message', 0))"
)

// savedAttempts says which rows of the table attempts are the attempts of
// one kind: limit names them, and the condition account picks those of the
// account with ID $1.
type savedAttempts struct {
	name    string // what [accountRows] calls them
	limit   string
	account string
}

var (
	// signInAttempts are failed sign-ins, and at setup failed claims, which
	// belong to no account.
	signInAttempts = savedAttempts{"failed sign-ins", "sign-in", "limit_name = 'sign-in' AND subject = (SELECT email FROM users WHERE id = $1)"}
	// codeAttempts are an account's wrong two-factor codes.
	codeAttempts = savedAttempts{"wrong codes", "totp", "limit_name = 'totp' AND subject = $1::bigint::text"}
	// resetLinkAttempts are an account's reset links as they count toward its
	// limits.
	resetLinkAttempts = savedAttempts{"counted reset links", "reset-link", "limit_name = 'reset-link' AND subject = $1::bigint::text"}
	// registrationRequests and resetRequests are visitors' requests, which
	// belong to no account.
	registrationRequests = savedAttempts{"registration requests", "registration", "false"}
	resetRequests        = savedAttempts{"reset requests", "reset-request", "false"}
	// verificationAttempts are an account's email verification links as they
	// count toward its limits.
	verificationAttempts = savedAttempts{"counted verification links", "verification-link", "limit_name = 'verification-link' AND subject = $1::bigint::text"}
	// testMessageAttempts are the test messages of system email an
	// administrator sent.
	testMessageAttempts = savedAttempts{"counted test messages", "test-message", "limit_name = 'test-message' AND subject = $1::bigint::text"}
)

// countAttempts returns how many of attempts are saved.
func countAttempts(t *testing.T, deployment *servertest.Deployment, attempts savedAttempts) int {
	t.Helper()
	return savedRows(t, deployment, "SELECT count(*) FROM transient.attempts WHERE limit_name = '"+attempts.limit+"'")
}

// accountAttempts returns how many of attempts the account with id has.
func accountAttempts(t *testing.T, deployment *servertest.Deployment, attempts savedAttempts, id int64) int {
	t.Helper()
	var count int
	require.NoError(t, deployment.DB.QueryRow(t.Context(),
		"SELECT count(*) FROM transient.attempts WHERE "+attempts.account, id).Scan(&count))
	return count
}

// when returns the condition by which a trigger fires for attempts alone,
// of row, NEW or OLD.
func (a savedAttempts) when(row string) string {
	return " WHEN (" + row + ".limit_name = '" + a.limit + "')"
}

// refuseDelete returns a trigger that refuses to delete one of attempts,
// with the function [refuseWrites] makes.
func (a savedAttempts) refuseDelete() string {
	return "CREATE TRIGGER refuse_write BEFORE DELETE ON transient.attempts FOR EACH ROW" + a.when("OLD") + " EXECUTE FUNCTION refuse_write()"
}

// refuseSave returns a trigger that refuses to save one of attempts, with the
// function [refuseWrites] makes.
func (a savedAttempts) refuseSave() string {
	return "CREATE TRIGGER refuse_write BEFORE INSERT ON transient.attempts FOR EACH ROW" + a.when("NEW") + " EXECUTE FUNCTION refuse_write()"
}

// refuseCommit returns a trigger that lets one of attempts be saved and
// refuses the commit, with the function [refuseWrites] makes.
func (a savedAttempts) refuseCommit() string {
	return "CREATE CONSTRAINT TRIGGER refuse_write AFTER INSERT ON transient.attempts DEFERRABLE INITIALLY DEFERRED FOR EACH ROW" + a.when("NEW") + " EXECUTE FUNCTION refuse_write()"
}

// commitLock is the key of the advisory lock a commit waits for once
// [savedAttempts.holdCommit] ran.
const commitLock = 42

// holdCommit returns a trigger that lets one of attempts be saved, and has
// the commit wait for [commitLock]. It waits on when PostgreSQL is asked to
// cancel the commit, as it is once the request ends, and then commits: the
// client that asked never learns it.
func (a savedAttempts) holdCommit() string {
	lock := fmt.Sprintf("PERFORM pg_advisory_xact_lock_shared(%d); RETURN NULL;", commitLock)
	return "CREATE FUNCTION hold_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN " + lock +
		" EXCEPTION WHEN query_canceled THEN " + lock + " END $$;" +
		"CREATE CONSTRAINT TRIGGER hold_commit AFTER INSERT ON transient.attempts" +
		" DEFERRABLE INITIALLY DEFERRED FOR EACH ROW" + a.when("NEW") + " EXECUTE FUNCTION hold_commit();"
}

// allowWrites drops the trigger of [savedAttempts.refuseDelete] or
// [savedAttempts.refuseCommit].
func (a savedAttempts) allowWrites() string {
	return "DROP TRIGGER refuse_write ON transient.attempts"
}

// saveSignInFailures saves n failed sign-ins for email from the client with
// prefix client at at, or n failed setups for an empty email. Real requests
// would meet the kit's limit on requests first.
func saveSignInFailures(t *testing.T, deployment *servertest.Deployment, email, client string, n int, at time.Time) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(), `INSERT INTO transient.attempts (limit_name, subject, client, created_at, expires_at)
		SELECT 'sign-in', nullif($1, ''), $2, $3::timestamptz, $3::timestamptz + interval '15 minutes' FROM generate_series(1, $4)`, email, client, at, n)
	require.NoError(t, err)
}

// signInFailure is a saved failed sign-in: the email typed, empty at setup,
// and the client's prefix.
type signInFailure struct{ Email, Client string }

// signInFailures returns the saved failed sign-ins, oldest first.
func signInFailures(t *testing.T, deployment *servertest.Deployment) []signInFailure {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT coalesce(subject, ''), client FROM transient.attempts WHERE limit_name = 'sign-in' ORDER BY id")
	require.NoError(t, err)
	failures, err := pgx.CollectRows(rows, pgx.RowToStructByPos[signInFailure])
	require.NoError(t, err)
	return failures
}

// saveCodeFailures saves n wrong codes of user at at.
func saveCodeFailures(t *testing.T, deployment *servertest.Deployment, user int64, n int, at time.Time) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(), `INSERT INTO transient.attempts (limit_name, subject, created_at, expires_at)
		SELECT 'totp', $1::bigint::text, $2::timestamptz, $2::timestamptz + interval '1 day' FROM generate_series(1, $3)`, user, at, n)
	require.NoError(t, err)
}

// codeAttemptsAt returns how many code attempts of user made at at are
// saved.
func codeAttemptsAt(t *testing.T, deployment *servertest.Deployment, user int64, at time.Time) int {
	t.Helper()
	var count int
	require.NoError(t, deployment.DB.QueryRow(t.Context(),
		"SELECT count(*) FROM transient.attempts WHERE limit_name = 'totp' AND subject = $1::bigint::text AND created_at = $2", user, at).Scan(&count))
	return count
}

// registrationAttempt is a saved registration request: the email it was sent
// a message to, and when.
type registrationAttempt struct {
	Email     string
	CreatedAt time.Time
}

// registrationAttempts returns the saved registration requests, oldest
// first.
func registrationAttempts(t *testing.T, deployment *servertest.Deployment) []registrationAttempt {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(),
		"SELECT subject, created_at FROM transient.attempts WHERE limit_name = 'registration' ORDER BY id")
	require.NoError(t, err)
	attempts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[registrationAttempt])
	require.NoError(t, err)
	for i := range attempts {
		attempts[i].CreatedAt = attempts[i].CreatedAt.UTC()
	}
	return attempts
}

// saveRegistrationAttempts saves n registration requests made at at, each of
// which sent email a message.
func saveRegistrationAttempts(t *testing.T, deployment *servertest.Deployment, n int, email string, at time.Time) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(), `INSERT INTO transient.attempts (limit_name, subject, created_at, expires_at)
		SELECT 'registration', $1, $2::timestamptz, $2::timestamptz + interval '1 day' FROM generate_series(1, $3::int)`, email, at, n)
	require.NoError(t, err)
}

// loseAttempts takes the table of attempts away, so nothing can be counted.
const loseAttempts = "ALTER TABLE transient.attempts RENAME TO attempts_gone"

// Statements that save $1 attempts made at $3.
const (
	// saveClientAttempts saves requests for a reset link from the client $2.
	saveClientAttempts = `INSERT INTO transient.attempts (limit_name, client, created_at, expires_at)
		SELECT 'reset-request', $2, $3::timestamptz, $3::timestamptz + interval '15 minutes' FROM generate_series(1, $1)`
	// saveLinkAttempts saves reset links counted for the account $2.
	saveLinkAttempts = `INSERT INTO transient.attempts (limit_name, subject, created_at, expires_at)
		SELECT 'reset-link', $2::bigint::text, $3::timestamptz, $3::timestamptz + interval '1 day' FROM generate_series(1, $1)`
	// saveVerificationAttempts saves verification links counted for the
	// account $2.
	saveVerificationAttempts = `INSERT INTO transient.attempts (limit_name, subject, created_at, expires_at)
		SELECT 'verification-link', $2::bigint::text, $3::timestamptz, $3::timestamptz + interval '1 day' FROM generate_series(1, $1)`
)

// countedRequest is a request for a reset link as it counts for its client.
type countedRequest struct {
	Client string
	At     time.Time
}

// countedRequests returns the requests for a reset link that are saved,
// oldest first.
func countedRequests(t *testing.T, deployment *servertest.Deployment) []countedRequest {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT client, created_at FROM transient.attempts WHERE limit_name = 'reset-request' ORDER BY id")
	require.NoError(t, err)
	requests, err := pgx.CollectRows(rows, pgx.RowToStructByPos[countedRequest])
	require.NoError(t, err)
	for i := range requests {
		requests[i].At = requests[i].At.UTC()
	}
	return requests
}

// countedLink is a reset link as it counts for the account it was sent to.
type countedLink struct {
	Account int64
	At      time.Time
}

// countedLinks returns the reset links that count for an account, oldest
// first.
func countedLinks(t *testing.T, deployment *servertest.Deployment) []countedLink {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT subject::bigint, created_at FROM transient.attempts WHERE limit_name = 'reset-link' ORDER BY created_at, id")
	require.NoError(t, err)
	links, err := pgx.CollectRows(rows, pgx.RowToStructByPos[countedLink])
	require.NoError(t, err)
	for i := range links {
		links[i].At = links[i].At.UTC()
	}
	return links
}

// saveSendAttempts saves n send attempts of the member with email at at, as
// if they had sent n messages then.
func saveSendAttempts(t *testing.T, deployment *servertest.Deployment, email string, n int, at time.Time) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(),
		`INSERT INTO transient.attempts (limit_name, subject, created_at, expires_at)
		SELECT 'send', id::text, $2::timestamptz, $2::timestamptz + interval '1 day' FROM users, generate_series(1, $3) WHERE email = $1`, email, at, n)
	require.NoError(t, err)
}

// saveTestMessages saves n test messages of system email counted at at, as if
// the administrator with email had sent them then.
func saveTestMessages(t *testing.T, deployment *servertest.Deployment, email string, n int, at time.Time) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(),
		`INSERT INTO transient.attempts (limit_name, subject, created_at, expires_at)
		SELECT 'test-message', id::text, $2::timestamptz, $2::timestamptz + interval '1 day' FROM users, generate_series(1, $3) WHERE email = $1`, email, at, n)
	require.NoError(t, err)
}

// savedSends returns how many outgoing messages and send attempts the
// deployment's database holds, for anyone.
func savedSends(t testing.TB, deployment *servertest.Deployment) (int64, int64) {
	t.Helper()
	var messages, attempts int64
	require.NoError(t, deployment.DB.QueryRow(t.Context(),
		"SELECT (SELECT count(*) FROM outgoing_messages), (SELECT count(*) FROM transient.attempts WHERE limit_name = 'send')").Scan(&messages, &attempts))
	return messages, attempts
}
