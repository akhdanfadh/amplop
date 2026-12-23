package mailjobs

import (
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
)

// deleteOwnRun deletes the one run in database of workflow, this build's
// own name for it, so that the run [dbosutiltest.LeaveOlderRun] then saves
// does the work in its place. That helper looks for such a run only under
// the older build's name and ID, so it misses one this build saves under
// another name and ID.
func deleteOwnRun(t testing.TB, database postgres.Settings, workflow string) {
	t.Helper()
	kit, err := dbosutil.NewClient(t.Context(), database, "amplop test", discard)
	require.NoError(t, err)
	defer func() { assert.NoError(t, kit.Close()) }()

	saved, err := dbos.ListWorkflows(kit.DBOS(), dbos.WithFilterName(workflow))
	require.NoError(t, err)
	require.Len(t, saved, 1)
	require.NoError(t, dbos.DeleteWorkflows(kit.DBOS(), []string{saved[0].ID}))
	left, err := dbos.ListWorkflows(kit.DBOS(), dbos.WithFilterName(workflow))
	require.NoError(t, err)
	require.Empty(t, left)
}
