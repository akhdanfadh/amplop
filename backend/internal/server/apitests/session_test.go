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
