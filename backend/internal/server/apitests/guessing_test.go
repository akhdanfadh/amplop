package apitests

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// guessedLine starts the warning that one account is guessed at from many
// clients: session's manyClients within its attemptWindow.
const guessedLine = `level=WARN msg="wrong passwords for one account from many clients" `

// The log warns once ten clients gave one account wrong passwords while
// they count, and names the account by its ID and how many clients there
// were. Nothing else tells an operator: each client by itself is under its
// limit.
func TestGuessingWarning(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		email  string
		others int           // the other clients that gave email a wrong password
		each   int           // how many each of them gave
		age    time.Duration // how long ago they did
		warned int           // how many clients the warning names; 0 for no warning
	}{
		{"nine other clients", servertest.MemberEmail, 9, 2, 14 * time.Minute, 10},
		{"thirteen other clients", servertest.MemberEmail, 13, 2, 14 * time.Minute, 14},
		{"eight other clients", servertest.MemberEmail, 8, 2, 14 * time.Minute, 0},
		{"nine other clients whose attempts no longer count", servertest.MemberEmail, 9, 2, 15 * time.Minute, 0},
		{"nine other clients, for an email without an account", "nobody@example.org", 9, 2, 14 * time.Minute, 0},
		// session's guessesRead, which is one fewer than there are.
		{"more attempts than a count reads", servertest.MemberEmail, 1000, 1, 14 * time.Minute, 1000},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given wrong passwords for one email from other clients, and nine
			// from as many clients for another.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			at := deployment.Clock.Now().Add(-c.age)
			for i := range c.others {
				saveSignInFailures(t, deployment, c.email, fmt.Sprintf("10.0.%d.%d/32", i/256, i%256), c.each, at)
			}
			for i := range 9 {
				saveSignInFailures(t, deployment, servertest.AdminEmail, fmt.Sprintf("198.51.100.%d/32", i), 1, at)
			}

			// When one more client gives a wrong password for it.
			status, body := postSignIn(t, api, deployment.Client, c.email, "a wrong password")

			// Then it is answered as ever, and the log warns or not.
			require.Equal(t, http.StatusUnauthorized, status, "body: %s", body)
			lines := logLines(deployment.Logs(), guessedLine)
			if c.warned == 0 {
				assert.Empty(t, lines)
				return
			}
			require.Len(t, lines, 1)
			assert.Contains(t, lines[0], fmt.Sprintf("%suser_id=%d clients=%d request_id=", guessedLine, memberID(t, deployment, c.email), c.warned))
		})
	}
}

// guessFromTen has ten clients, one after another, give email a wrong
// password at api, a [behindProxy] copy, and returns how many warnings the
// log then holds about the account with email.
func guessFromTen(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, email string) int {
	t.Helper()
	for i := range 10 {
		got := answerOf(t, deployment.Client, from(fmt.Sprintf("192.0.2.%d", i), signInRequest(t, api, email, "a wrong password")))
		require.Equal(t, http.StatusUnauthorized, got.status, "body: %s", got.body)
	}
	return len(logLines(deployment.Logs(), fmt.Sprintf("%suser_id=%d ", guessedLine, memberID(t, deployment, email))))
}

// The log warns about one account once a day, so an attack that lasts for
// weeks does not fill it. The guesses that come before the tenth client's do
// not use the day up.
func TestGuessingWarningOnceADay(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		after    time.Duration
		warnings int
	}{
		{"a second before a day is over, no other warning", 24*time.Hour - time.Second, 1},
		{"after a day, another warning", 24 * time.Hour, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given an account the log has just warned about.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, behindProxy)
			require.Equal(t, 1, guessFromTen(t, deployment, api, servertest.MemberEmail))
			deployment.Clock.Advance(c.after)

			// When it is guessed at again.
			warnings := guessFromTen(t, deployment, api, servertest.MemberEmail)

			// Then
			assert.Equal(t, c.warnings, warnings)
		})
	}
}

// A warning about one account keeps none about another from the log.
func TestGuessingWarningForEach(t *testing.T) {
	t.Parallel()
	// Given an account the log has just warned about.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, behindProxy)
	require.Equal(t, 1, guessFromTen(t, deployment, api, servertest.MemberEmail))

	// When another is guessed at.
	warnings := guessFromTen(t, deployment, api, servertest.AdminEmail)

	// Then the log warns about that one too.
	assert.Equal(t, 1, warnings)
}

// The clients are counted after the password was found wrong, so what
// happens to the count never changes the answer: a client that has left is
// counted too, or guessing that never waits for an answer would never be
// logged, and a count that fails is logged.
func TestGuessingCount(t *testing.T) {
	t.Parallel()
	// countHeld returns a deployment where nine clients gave a wrong password
	// for email, a tenth client's request that waits to count them, and what
	// ends the wait after running statement.
	countHeld := func(t *testing.T, ctx context.Context, email string) (*servertest.Deployment, <-chan awayAnswer, func(statement string)) {
		t.Helper()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		for i := range 9 {
			saveSignInFailures(t, deployment, email, fmt.Sprintf("203.0.113.%d/32", i), 1, deployment.Clock.Now())
		}
		// 1. Hold the commit of the request's own attempt.
		_, err := deployment.DB.Exec(t.Context(), signInAttempts.holdCommit())
		require.NoError(t, err)
		commit := takeLocks(t, deployment, "SELECT pg_advisory_xact_lock($1)", commitLock)
		answered := make(chan awayAnswer, 1)
		request := signInRequest(t, api, email, "a wrong password").WithContext(ctx)
		postgrestest.Blocked(t, deployment.DB, func() error {
			got := <-sendAway(deployment.Client, request)
			answered <- got
			return got.err
		}, "the attempt's commit did not wait")
		// 2. Ask for the whole table behind it, so the table is taken as soon
		// as the attempt is saved, while the password is hashed.
		table, err := deployment.DB.Begin(t.Context())
		require.NoError(t, err)
		t.Cleanup(func() { table.Rollback(context.Background()) }) //nolint:errcheck // Its error only says the transaction already ended.
		locked := postgrestest.Blocked(t, deployment.DB, func() error {
			_, err := table.Exec(t.Context(), "LOCK TABLE transient.attempts IN ACCESS EXCLUSIVE MODE")
			return err
		}, "the table's lock did not wait for the attempt")
		// 3. Let the attempt be saved. The count then waits for the table.
		require.NoError(t, commit.Rollback(t.Context()))
		require.NoError(t, postgrestest.Receive(t, locked, "the table was not locked"))
		require.EventuallyWithT(t, func(collect *assert.CollectT) {
			var waiting int
			require.NoError(collect, deployment.DB.QueryRow(t.Context(),
				"SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND backend_type = 'client backend'").Scan(&waiting))
			assert.Equal(collect, 1, waiting)
		}, signInWait, signInPoll, "the count did not wait")
		return deployment, answered, func(statement string) {
			_, err := table.Exec(t.Context(), statement)
			require.NoError(t, err)
			require.NoError(t, table.Commit(t.Context()))
		}
	}

	t.Run("a client that left is counted", func(t *testing.T) {
		t.Parallel()
		// Given the tenth client's request, waiting to count the clients.
		request, leave := context.WithCancel(t.Context())
		defer leave()
		deployment, answered, release := countHeld(t, request, servertest.MemberEmail)

		// When the client leaves, and then the count goes on.
		leave()
		require.ErrorIs(t, postgrestest.Receive(t, answered, "the client did not leave").err, context.Canceled)
		release("SELECT 1")

		// Then the log warns.
		require.Eventually(t, func() bool { return len(logLines(deployment.Logs(), guessedLine)) == 1 }, signInWait, signInPoll, "the log did not warn")
	})

	// A failure is logged only when the count ran. It must run for an email
	// without an account too, or a sooner answer would tell that it has none.
	for _, c := range []struct{ name, email string }{
		{"a count that fails is logged", servertest.MemberEmail},
		{"a count that fails is logged for an email without an account", "nobody@example.org"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given the tenth client's request, waiting to count the clients.
			deployment, answered, release := countHeld(t, t.Context(), c.email)

			// When the count finds no table.
			release(loseAttempts)

			// Then the client still reads that the password is wrong, and the
			// log says why no one was counted.
			got := postgrestest.Receive(t, answered, "the request did not end")
			require.NoError(t, got.err)
			assert.Equal(t, http.StatusUnauthorized, got.status, "body: %s", got.body)
			assert.Empty(t, logLines(deployment.Logs(), guessedLine))
			lines := logLines(deployment.Logs(), `level=WARN msg="wrong passwords not counted across clients" `)
			require.Len(t, lines, 1)
			assert.Contains(t, lines[0], "count clients of sign-in attempts: ")
		})
	}
}
