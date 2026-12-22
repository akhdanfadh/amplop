package apitests

import (
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// The worker's cleanup deletes sign-in and setup attempts no limit has
// counted for an hour or more, through more than one batch, and keeps the
// rest.
func TestSessionAttemptCleanup(t *testing.T) {
	t.Parallel()
	// Given more old attempts than one batch deletes (session's
	// cleanupBatch), some of them setup's, and one a minute newer. An
	// attempt counts for 15 minutes (session's attemptWindow).
	deployment := servertest.NewDeployment(t, servertest.Options{})
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	old := deployment.Clock.Now().Add(-15*time.Minute - time.Hour)
	saveSignInFailures(t, deployment, "old@example.org", otherClient, 1000, old)
	saveSignInFailures(t, deployment, "", otherClient, 1, old)
	saveSignInFailures(t, deployment, "kept@example.org", otherClient, 1, old.Add(time.Minute))

	// When the cleanup's schedule fires.
	_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), signInAttemptCleanup)
	require.NoError(t, err)
	deployment.WaitForJobs(t)

	// Then only the newer one is left.
	rows, err := deployment.DB.Query(t.Context(), "SELECT coalesce(email, '') FROM sign_in_attempts")
	require.NoError(t, err)
	kept, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	assert.Equal(t, []string{"kept@example.org"}, kept)
}

// The worker's cleanup deletes sessions that ended an hour or more ago, by
// either limit, through more than one batch, and keeps the rest.
func TestSessionCleanup(t *testing.T) {
	t.Parallel()
	// Given more sessions past their expiry than one batch deletes
	// (session's cleanupBatch), one nobody has used for too long, and three
	// to keep: one of each kind that ended within the hour, and a live one.
	// A session ends after seven days without use (session's idleTimeout).
	deployment := servertest.NewDeployment(t, servertest.Options{})
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member, now := memberID(t, deployment, servertest.MemberEmail), deployment.Clock.Now()
	_, err := deployment.DB.Exec(t.Context(), "DELETE FROM sessions")
	require.NoError(t, err)
	save := func(name string, n int, lastUsedAt, expiresAt time.Time) {
		_, err := deployment.DB.Exec(t.Context(), `INSERT INTO sessions (token_hash, user_id, user_agent, created_at, last_used_at, expires_at)
			SELECT sha256(($2::text || n)::bytea), $1, $2, $3, $3, $4 FROM generate_series(1, $5) AS n`, member, name, lastUsedAt, expiresAt, n)
		require.NoError(t, err)
	}
	idleSince := now.AddDate(0, 0, -7)
	save("expired", 1000, now.Add(-2*time.Hour), now.Add(-time.Hour))
	save("idle", 1, idleSince.Add(-time.Hour), now.Add(time.Hour))
	save("just expired", 1, now.Add(-2*time.Hour), now.Add(-59*time.Minute))
	save("just idle", 1, idleSince.Add(-59*time.Minute), now.Add(time.Hour))
	save("live", 1, now, now.Add(time.Hour))

	// When the cleanup's schedule fires.
	_, err = dbos.TriggerSchedule[any](deployment.Jobs(t), sessionCleanup)
	require.NoError(t, err)
	deployment.WaitForJobs(t)

	// Then those three are left.
	rows, err := deployment.DB.Query(t.Context(), "SELECT user_agent FROM sessions")
	require.NoError(t, err)
	kept, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"just expired", "just idle", "live"}, kept)
}

// The worker's cleanup deletes sign-in challenges that expired an hour or
// more ago, through more than one batch, and keeps the rest.
func TestSessionChallengeCleanup(t *testing.T) {
	t.Parallel()
	// Given more expired challenges than one batch deletes, one that
	// expired within the hour, and a live one.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member, now := memberID(t, deployment, servertest.MemberEmail), deployment.Clock.Now()
	kept := []time.Time{now.Add(-59 * time.Minute), now.Add(time.Minute)}
	_, err := deployment.DB.Exec(t.Context(), `INSERT INTO sign_in_challenges (token_hash, user_id, expires_at)
		SELECT sha256(n::text::bytea), $1, $2 FROM generate_series(1, 1001) AS n`, member, now.Add(-time.Hour))
	require.NoError(t, err)
	_, err = deployment.DB.Exec(t.Context(), `INSERT INTO sign_in_challenges (token_hash, user_id, expires_at)
		VALUES (decode('01', 'hex'), $1, $2), (decode('02', 'hex'), $1, $3)`, member, kept[0], kept[1])
	require.NoError(t, err)

	// When the cleanup's schedule fires.
	_, err = dbos.TriggerSchedule[any](deployment.Jobs(t), challengeCleanup)
	require.NoError(t, err)
	deployment.WaitForJobs(t)

	// Then those two are left.
	rows, err := deployment.DB.Query(t.Context(), "SELECT expires_at FROM sign_in_challenges ORDER BY expires_at")
	require.NoError(t, err)
	left, err := pgx.CollectRows(rows, pgx.RowTo[time.Time])
	require.NoError(t, err)
	for i := range left {
		left[i] = left[i].UTC()
	}
	assert.Equal(t, kept, left)
}
